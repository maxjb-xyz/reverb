import type { Track } from './types'
import { streamUrl } from './libraryApi'
import { createWebAudioMixer, type Mixer } from './audioMixer'
import {
  EMPTY_QUEUE,
  addToQueue,
  appendToContext,
  clearQueued,
  moveItem,
  playNext,
  removeAt,
  restoreQueue,
  shuffleQueue,
  startQueue,
  unshuffleQueue,
  wrapQueue,
  type PlayQueue,
  type QueueTrack,
} from './playQueue'

export type RepeatMode = 'off' | 'all' | 'one'

export interface AudioElement {
  src: string
  currentTime: number
  duration: number
  volume: number
  paused: boolean
  play(): Promise<void>
  pause(): void
  load(): void
  buffered: { length: number; end(i: number): number; start(i: number): number }
  // Optional so tests can leave them out; every browser has them.
  readyState?: number
  error?: { code: number } | null
  seekable?: { length: number; end(i: number): number; start(i: number): number }
  addEventListener(type: string, cb: () => void): void
  removeEventListener(type: string, cb: () => void): void
}

export interface PlayerState {
  /** In play order: what sits after `index` plays next, shuffled or not. */
  queue: QueueTrack[]
  index: number
  current: QueueTrack | null
  playing: boolean
  currentTimeMs: number
  durationMs: number
  bufferedMs: number
  volume: number
  shuffle: boolean
  repeat: RepeatMode
  /** Crossfade length in ms; 0 = off. */
  crossfadeMs: number
  /** A voice-over line (the DJ) is playing over the music. */
  speaking: boolean
  /** The stream dropped and the player is trying to pick the song up again. */
  reconnecting: boolean
  /** Playback pauses when the current song ends (sleep timer). */
  stopAfterCurrent: boolean
}

export interface SpeakOptions {
  /** Music level while the line plays, 0..1 (default 0.25). */
  duckTo?: number
}

const DUCK_TO = 0.25
const DUCK_DOWN_MS = 400
const DUCK_UP_MS = 800

/** Longest crossfade the player offers. */
export const MAX_CROSSFADE_MS = 12_000

// Track changes. The next song is already loaded on the second element, so it
// can start the moment the current one ends. Waiting for the `ended` event
// still leaves an audible hole, so the change is timed to land just before it.
const HANDOVER_WINDOW_MS = 1_200
const HANDOVER_LEAD_MS = 60
/** How long the old element may run on after a handover before it is reused. */
const HANDOVER_TAIL_MS = 400
/** HTMLMediaElement.HAVE_FUTURE_DATA: enough is loaded to start playing. */
const HAVE_FUTURE_DATA = 3

/** Waits between attempts to pick a dropped stream up again. */
const RETRY_DELAYS_MS = [500, 1_000, 2_000, 4_000, 8_000, 15_000]
/** MediaError.MEDIA_ERR_DECODE: the file itself is broken; trying again won't help. */
const MEDIA_ERR_DECODE = 3

const GAIN_RAMP_MS = 400
const RAMP_STEP_MS = 40

/** What survives a reload: enough to put the player back where it was, paused. */
export interface PlayerSnapshot {
  queue: QueueTrack[]
  index: number
  positionMs: number
  volume: number
  shuffle: boolean
  repeat: RepeatMode
}

function realAudioFactory(): AudioElement {
  return new Audio() as unknown as AudioElement
}

export class AudioEngine {
  private factory: () => AudioElement
  private resolveSrc: (t: Track) => string
  private makeMixer: () => Mixer | null
  // Two elements ("decks"). `active` is the one the listener hears and the
  // engine follows; `preload` warms up the next track. A crossfade starts the
  // next track on `preload` and then swaps the two.
  private active: AudioElement
  private preload: AudioElement
  private listeners = new Set<(s: PlayerState) => void>()

  private q: PlayQueue = EMPTY_QUEUE
  private playing = false
  private currentTimeMs = 0
  private durationMs = 0
  private bufferedMs = 0
  private volume = 1
  private shuffle = false
  private repeat: RepeatMode = 'off'

  // What `preload` holds. Kept here because an element reports its src as an
  // absolute URL, which never equals the relative one it was given.
  private preloadSrc = ''

  // stream-error recovery
  private consecutiveErrors = 0
  private repeatOneReloadAttempted = false
  private retry: { attempt: number; at: number; timer: ReturnType<typeof setTimeout> | null } | null = null

  private handover: ReturnType<typeof setTimeout> | null = null
  private stopAfterCurrent = false

  // Loudness. Songs carry a gain in dB (see setTrackGain); an element can only
  // be turned down, so quiet songs are raised as far as the volume allows.
  private normalize = false
  private gains = new Map<string, number>()
  private loaded = new Map<AudioElement, string>() // element -> track id
  private duck = 1 // voice-over level when there is no mixer
  private trim = 1 // sleep-timer fade
  private ramps = new Map<string, ReturnType<typeof setInterval>>()

  // Position to resume from once a restored track is first loaded (see restore()).
  private resumeAtMs = 0
  private pendingRestore = false

  // Crossfade. The mixer is made the first time it is needed (undefined until
  // then, null if the browser has no Web Audio). `fading` is the outgoing
  // element while a crossfade or a gapless handover runs.
  private crossfadeMs = 0
  private mixer: Mixer | null | undefined = undefined
  private routed = false
  private fading: { el: AudioElement; timer: ReturnType<typeof setTimeout> } | null = null

  // Voice-over: a third element made on first use, and the line playing on it.
  private voice: AudioElement | null = null
  private line: { finish: () => void } | null = null

  constructor(
    factory: () => AudioElement = realAudioFactory,
    resolveSrc: (t: Track) => string = (t) => streamUrl(t.id),
    mixerFactory: () => Mixer | null = createWebAudioMixer,
  ) {
    this.factory = factory
    this.resolveSrc = resolveSrc
    this.makeMixer = mixerFactory
    this.active = this.factory()
    this.preload = this.factory()
    this.bind(this.active)
  }

  // Only the active element drives the engine. Note: preload errors are
  // intentionally not handled — a preload error should null/ignore the preload
  // src silently, never advance the queue.
  private static readonly EVENTS = [
    'timeupdate',
    'durationchange',
    'progress',
    'ended',
    'play',
    'pause',
    'playing',
    'error',
  ] as const

  private handler(type: (typeof AudioEngine.EVENTS)[number]): () => void {
    switch (type) {
      case 'ended':
        return this.onEnded
      case 'play':
      case 'pause':
        return this.onPlayState
      case 'playing':
        return this.onPlaying
      case 'error':
        return this.onError
      default:
        return this.onTime
    }
  }

  private bind(el: AudioElement) {
    for (const type of AudioEngine.EVENTS) el.addEventListener(type, this.handler(type))
  }

  private unbind(el: AudioElement) {
    for (const type of AudioEngine.EVENTS) el.removeEventListener(type, this.handler(type))
  }

  private onTime = () => {
    // A song being reloaded (or about to be) reports 0 until it is back where
    // it was; do not let that overwrite the listener's place.
    if (this.retry || this.pendingRestore) return
    this.currentTimeMs = Math.round((this.active.currentTime || 0) * 1000)
    this.durationMs = Number.isFinite(this.active.duration)
      ? Math.round((this.active.duration || 0) * 1000)
      : this.durationMs
    const b = this.active.buffered
    if (b && b.length > 0) {
      this.bufferedMs = Math.round(b.end(b.length - 1) * 1000)
    }
    if (this.shouldCrossfade()) this.startCrossfade()
    else this.planHandover()
    this.emit()
  }

  private onPlayState = () => {
    // While reconnecting, the element pauses and plays on its own account.
    if (this.retry) return
    this.playing = !this.active.paused
    if (!this.active.paused) {
      // Successful play: reset error counters so isolated dead tracks don't accumulate
      this.consecutiveErrors = 0
      this.repeatOneReloadAttempted = false
    }
    this.emit()
  }

  private onError = () => {
    if (this.shouldRetry()) {
      this.scheduleRetry()
      return
    }
    if (this.retry) {
      // Still nothing after every attempt: the server is down, not the song.
      // Hold the listener's place instead of burning through the queue.
      this.pause()
      return
    }
    if (this.repeat === 'one') {
      // Attempt ONE reload on the pinned track. If the reload itself fires another error,
      // stop — never skip off the pinned track under repeat-one.
      if (!this.repeatOneReloadAttempted) {
        this.repeatOneReloadAttempted = true
        this.active.currentTime = 0
        this.startActive()
        // playing stays true; let the next error (if any) fall through to the stop branch
        return
      }
      // Second failure: stop, do not advance
      this.playing = false
      this.emit()
      return
    }

    this.consecutiveErrors++
    if (this.consecutiveErrors >= 3) {
      // Backend-down storm: stop to prevent infinite skip loop
      this.playing = false
      this.consecutiveErrors = 0
      this.emit()
      return
    }

    // Skip the dead track and autoplay the next one
    this.advance(1, true)
  }

  /**
   * A song that was playing and lost its stream (a tunnel, wifi to mobile, a
   * server restart) is worth waiting for. One that never started because the
   * file is gone is not: that skips.
   */
  private shouldRetry(): boolean {
    if (this.retry) return this.retry.attempt < RETRY_DELAYS_MS.length
    if (!this.playing || this.active.error?.code === MEDIA_ERR_DECODE) return false
    const offline = typeof navigator !== 'undefined' && navigator.onLine === false
    return offline || this.currentTimeMs > 0
  }

  private scheduleRetry() {
    const attempt = this.retry?.attempt ?? 0
    if (this.retry?.timer) clearTimeout(this.retry.timer)
    const at = this.retry?.at ?? this.currentTimeMs
    this.retry = {
      attempt: attempt + 1,
      at,
      timer: setTimeout(() => {
        if (!this.retry) return
        this.retry.timer = null
        this.reloadAt(this.retry.at)
      }, RETRY_DELAYS_MS[attempt]),
    }
    this.emit()
  }

  private cancelRetry() {
    if (this.retry?.timer) clearTimeout(this.retry.timer)
    this.retry = null
  }

  /** The browser is back online: do not sit out the rest of the wait. */
  reconnectNow() {
    if (!this.retry?.timer) return
    clearTimeout(this.retry.timer)
    // Being offline is not the stream's fault: start counting afresh.
    this.retry = { attempt: 0, at: this.retry.at, timer: null }
    this.reloadAt(this.retry.at)
  }

  /** The stream is really running again. */
  private onPlaying = () => {
    if (!this.retry) return
    this.retry = null
    this.playing = !this.active.paused
    this.emit()
  }

  /** Load the current song again and carry on from `ms`. */
  private reloadAt(ms: number) {
    const t = this.current()
    if (!t) return
    this.active.src = this.resolveSrc(t)
    this.active.load()
    if (ms > 0) this.active.currentTime = ms / 1000
    this.currentTimeMs = ms
    if (this.playing) this.startActive()
  }

  private onEnded = () => {
    if (this.stopAfterCurrent) {
      this.finishForNow()
      return
    }
    if (this.repeat === 'one') {
      this.active.currentTime = 0
      this.startActive()
      this.playing = true
      this.emit()
      return
    }
    this.advance(1, true)
  }

  subscribe(cb: (s: PlayerState) => void): () => void {
    this.listeners.add(cb)
    cb(this.getState())
    return () => this.listeners.delete(cb)
  }

  getState(): PlayerState {
    return {
      queue: this.q.items,
      index: this.q.index,
      current: this.current(),
      playing: this.playing,
      currentTimeMs: this.currentTimeMs,
      durationMs: this.durationMs,
      bufferedMs: this.bufferedMs,
      volume: this.volume,
      shuffle: this.shuffle,
      repeat: this.repeat,
      crossfadeMs: this.crossfadeMs,
      speaking: this.line !== null,
      reconnecting: this.retry !== null,
      stopAfterCurrent: this.stopAfterCurrent,
    }
  }

  private current(): QueueTrack | null {
    return this.q.items[this.q.index] ?? null
  }

  private emit() {
    const s = this.getState()
    this.listeners.forEach((cb) => cb(s))
  }

  setQueue(tracks: Track[], startIndex = 0) {
    this.q = startQueue(tracks, startIndex)
    if (this.shuffle) this.q = shuffleQueue(this.q)
    this.emit()
  }

  /**
   * Put a saved session back, paused. Nothing is fetched until the listener
   * presses play: the track is only loaded then, and starts from the saved
   * position. Ignored if something is already queued.
   */
  restore(snap: PlayerSnapshot) {
    if (this.q.items.length > 0 || snap.queue.length === 0) return
    this.q = restoreQueue(snap.queue, snap.index)
    this.shuffle = snap.shuffle
    this.repeat = snap.repeat
    this.volume = Math.min(1, Math.max(0, snap.volume))
    this.applyVolume()
    const current = this.q.items[this.q.index]
    this.durationMs = current.durationMs || 0
    this.resumeAtMs = Math.max(0, Math.min(snap.positionMs, this.durationMs || snap.positionMs))
    this.currentTimeMs = this.resumeAtMs
    this.pendingRestore = true
    this.playing = false
    this.emit()
  }

  /**
   * Take over a session from another device: replace whatever is queued with
   * `snap`, positioned where it was, and start playing if `autoplay`. Unlike
   * restore() this always replaces the queue.
   */
  adopt(snap: PlayerSnapshot, autoplay: boolean) {
    this.line?.finish()
    this.settle()
    this.active.pause()
    this.playing = false
    this.bufferedMs = 0
    this.q = EMPTY_QUEUE
    this.pendingRestore = false
    this.resumeAtMs = 0
    if (snap.queue.length === 0) {
      this.currentTimeMs = 0
      this.durationMs = 0
      this.shuffle = snap.shuffle
      this.repeat = snap.repeat
      this.emit()
      return
    }
    this.restore(snap)
    if (autoplay) this.play()
  }

  playTrackList(tracks: Track[], startIndex: number) {
    this.setQueue(tracks, startIndex)
    this.loadCurrent(true)
  }

  /** Continue the context: the song goes to the very end (radio, the DJ). */
  enqueue(track: Track) {
    this.changeQueue(appendToContext(this.q, [track]))
  }

  /** Play these right after the current song. */
  playNext(tracks: Track[]) {
    this.changeQueue(playNext(this.q, tracks))
  }

  /** Play these after anything already queued, before the rest of the context. */
  addToQueue(tracks: Track[]) {
    this.changeQueue(addToQueue(this.q, tracks))
  }

  /** Drop the upcoming songs the listener queued. */
  clearQueued() {
    this.changeQueue(clearQueued(this.q))
  }

  moveItem(from: number, to: number) {
    this.changeQueue(moveItem(this.q, from, to))
  }

  removeAt(i: number) {
    if (i < 0 || i >= this.q.items.length) return
    const wasCurrent = i === this.q.index
    this.changeQueue(removeAt(this.q, i))
    if (wasCurrent) {
      if (this.q.index < 0) this.active.pause()
      this.loadCurrent(this.playing)
    }
  }

  /** Swap in an edited queue. The song playing now is not touched. */
  private changeQueue(q: PlayQueue) {
    if (q === this.q) return
    this.q = q
    this.cancelHandover()
    this.preloadNext()
    this.emit()
  }

  private loadCurrent(autoplay: boolean, resume = false) {
    this.settle()
    const t = this.current()
    if (!t) {
      this.playing = false
      this.emit()
      return
    }
    const src = this.resolveSrc(t)
    // A restored session resumes where it stopped; every other load starts at 0.
    // Only play() resumes; skipping or picking another track drops the saved position.
    const resumeAt = resume ? this.resumeAtMs : 0
    this.resumeAtMs = 0
    this.pendingRestore = false
    const swapped = resumeAt === 0 && this.isPreloaded(src)
    if (swapped) {
      const old = this.active
      this.swapDecks()
      old.pause()
    } else {
      this.active.src = src
      this.active.load()
    }
    this.loaded.set(this.active, t.id)
    this.applyVolume()
    this.currentTimeMs = resumeAt
    this.durationMs = t.durationMs || 0
    this.bufferedMs = 0
    if (resumeAt > 0) this.active.currentTime = resumeAt / 1000
    if (autoplay) {
      this.route()
      this.startActive(swapped)
      this.playing = true
    }
    this.preloadNext()
    this.emit()
  }

  /** The second element holds `src` and has loaded enough of it to start. */
  private isPreloaded(src: string): boolean {
    const el = this.preload
    return !this.fading && this.preloadSrc === src && !el.error && (el.readyState ?? 0) >= HAVE_FUTURE_DATA
  }

  /** Make the preloaded element the one the engine follows. */
  private swapDecks() {
    this.unbind(this.active)
    ;[this.active, this.preload] = [this.preload, this.active]
    this.preloadSrc = ''
    this.bind(this.active)
    if (this.active.currentTime !== 0) this.active.currentTime = 0
  }

  private preloadNext() {
    // The outgoing track is still on `preload` while a crossfade runs.
    // A restored session loads nothing until the listener presses play.
    if (this.fading || this.pendingRestore || !this.active.src) return
    const next = this.peekNext()
    if (!next) return
    const src = this.resolveSrc(next)
    if (src === this.preloadSrc && !this.preload.error) return
    this.preload.src = src
    this.preloadSrc = src
    this.loaded.set(this.preload, next.id)
    this.applyVolume()
    this.preload.load()
  }

  /**
   * Start the active element. A browser that blocks autoplay (no tap on this
   * page yet, e.g. playback moved here from another device) rejects play();
   * then the player shows paused instead of pretending to play.
   *
   * Phones may allow sound only on elements a tap has started. If that blocks
   * the element just swapped in, play the song on the other one instead.
   */
  private startActive(swapped = false) {
    const el = this.active
    const p = el.play() as Promise<void> | undefined
    if (p && typeof p.catch === 'function') {
      p.catch((err: unknown) => {
        if ((err as { name?: string } | null)?.name !== 'NotAllowedError' || el !== this.active || !this.playing) return
        const t = this.current()
        if (swapped && t) {
          this.stopFade()
          this.swapDecks()
          this.active.src = this.resolveSrc(t)
          this.loaded.set(this.active, t.id)
          this.applyVolume()
          this.active.load()
          this.startActive()
          return
        }
        this.playing = false
        this.emit()
      })
    }
  }

  play() {
    if (this.current()) {
      if (!this.active.src || this.pendingRestore) this.loadCurrent(true, true)
      else {
        this.route()
        this.startActive()
        this.playing = true
      }
    }
    this.emit()
  }

  pause() {
    this.line?.finish()
    // Paused while reconnecting: load the song afresh on the next play.
    const reload = this.retry !== null
    const at = this.retry?.at ?? this.currentTimeMs
    this.settle()
    this.active.pause()
    this.playing = false
    if (reload) {
      this.pendingRestore = true
      this.resumeAtMs = at
    }
    this.emit()
  }

  toggle() {
    if (this.playing) this.pause()
    else this.play()
  }

  /** The song after the current one, or null at the end with repeat off. */
  private peekNext(): QueueTrack | null {
    const next = this.q.items[this.q.index + 1]
    if (next) return next
    if (this.repeat !== 'all' || this.q.items.length === 0) return null
    return wrapQueue(this.q).items[0]
  }

  /**
   * Move the queue position one step without loading anything. False when
   * there is nowhere to go (end of the queue with repeat off).
   */
  private step(dir: 1 | -1): boolean {
    const n = this.q.items.length
    if (n === 0) return false
    const ni = this.q.index + dir
    if (ni >= n) {
      if (this.repeat !== 'all') return false
      this.q = wrapQueue(this.q)
      return true
    }
    this.q = { items: this.q.items, index: Math.max(0, ni) }
    return true
  }

  private advance(dir: 1 | -1, fromEnded = false) {
    if (this.q.items.length === 0) return
    if (!this.step(dir)) {
      if (fromEnded) {
        this.settle()
        this.playing = false
        this.emit()
      }
      return
    }
    this.loadCurrent(this.playing || fromEnded)
  }

  playAt(index: number) {
    if (index < 0 || index >= this.q.items.length) return
    this.q = { items: this.q.items, index }
    this.loadCurrent(true)
  }

  next() {
    this.advance(1)
  }

  prev() {
    // restart current if >3s in, else go back
    if (this.currentTimeMs > 3000) {
      this.seekMs(0)
      return
    }
    this.advance(-1)
  }

  seekMs(ms: number) {
    const clamped = Math.max(0, this.durationMs > 0 ? Math.min(ms, this.durationMs) : ms)
    // Scrubbing a restored-but-not-yet-loaded track moves its resume point.
    if (this.pendingRestore) this.resumeAtMs = clamped
    if (this.retry) this.retry.at = clamped
    this.cancelHandover()
    this.currentTimeMs = clamped
    if (this.retry?.timer) {
      this.emit() // waiting to reconnect: it picks up from here
      return
    }
    if (this.pendingRestore || this.canSeekTo(clamped / 1000)) this.active.currentTime = clamped / 1000
    else this.reloadAt(clamped)
    this.emit()
  }

  /**
   * A song being converted for the first time arrives as a live stream the
   * browser can only seek inside what it already has. By the time the listener
   * jumps ahead the server usually has the whole file, so asking again gives a
   * seekable one.
   */
  private canSeekTo(sec: number): boolean {
    const r = this.active.seekable
    if (!r || (this.active.readyState ?? 0) === 0) return true
    for (let i = 0; i < r.length; i++) if (sec >= r.start(i) - 0.5 && sec <= r.end(i) + 0.5) return true
    return false
  }

  /**
   * Crossfade length in ms (0 turns it off, clamped to MAX_CROSSFADE_MS).
   * Turning it on while something plays routes the player through Web Audio
   * right away, so call it from a user gesture.
   */
  setCrossfade(ms: number) {
    this.crossfadeMs = Number.isFinite(ms) ? Math.min(MAX_CROSSFADE_MS, Math.max(0, Math.round(ms))) : 0
    if (this.crossfadeMs > 0 && this.playing) this.route()
    this.emit()
  }

  /**
   * Route both elements through the mixer, once, when a feature needs it. Kept
   * lazy on purpose: an element wrapped by Web Audio plays only through it, so
   * people who never turn crossfade on keep the plain element path.
   */
  private route(force = false): boolean {
    if (!force && this.crossfadeMs <= 0 && !this.routed) return false
    if (this.mixer === undefined) this.mixer = this.makeMixer()
    if (!this.mixer) return false
    if (!this.routed) {
      this.routed = this.mixer.connect(this.active) && this.mixer.connect(this.preload)
    }
    this.mixer.resume()
    return this.routed
  }

  private shouldCrossfade(): boolean {
    if (this.crossfadeMs <= 0 || !this.playing || this.fading || this.pendingRestore) return false
    if (this.repeat === 'one' || this.stopAfterCurrent || !this.routed || !this.mixer) return false
    if (this.durationMs < this.crossfadeMs * 2) return false
    const left = this.durationMs - this.currentTimeMs
    if (left > this.crossfadeMs || left <= 0) return false
    return this.peekNext() !== null
  }

  /** Start the next track on the other element and fade between the two. */
  private startCrossfade() {
    const mixer = this.mixer
    if (!mixer) return
    const ms = Math.min(this.crossfadeMs, this.durationMs - this.currentTimeMs)
    if (!this.step(1)) return
    this.startIncoming(ms)
    mixer.setGain(this.active, 0)
    mixer.fade(this.active, 0, 1, ms)
    mixer.fade(this.preload, 1, 0, ms)
  }

  /** Start the current song on the other element while the old one plays out. */
  private startIncoming(tailMs: number) {
    const next = this.q.items[this.q.index]
    const src = this.resolveSrc(next)
    const incoming = this.preload
    if (this.preloadSrc !== src || incoming.error) {
      incoming.src = src
      incoming.load()
    }
    this.loaded.set(incoming, next.id)
    this.swapDecks()
    const outgoing = this.preload
    this.applyVolume()
    this.currentTimeMs = 0
    this.durationMs = next.durationMs || 0
    this.bufferedMs = 0
    this.fading = { el: outgoing, timer: setTimeout(() => this.finishFade(), tailMs) }
    this.startActive(true)
  }

  /**
   * Near the end of a song, time the change to the preloaded next one so there
   * is no gap. Skipped when the length is not certain (a bad header, a live
   * conversion): then the `ended` event does it.
   */
  private planHandover() {
    if (this.handover || this.fading || !this.playing || this.pendingRestore || this.retry) return
    if (this.repeat === 'one' || this.stopAfterCurrent) return
    const el = this.active
    if (!Number.isFinite(el.duration) || el.duration <= 0) return
    const left = (el.duration - el.currentTime) * 1000
    if (left > HANDOVER_WINDOW_MS || left <= HANDOVER_LEAD_MS) return
    const tagged = this.current()?.durationMs ?? 0
    if (tagged > 0 && Math.abs(el.duration * 1000 - tagged) > 1_500) return
    const next = this.peekNext()
    if (!next || !this.isPreloaded(this.resolveSrc(next))) return
    this.handover = setTimeout(() => {
      this.handover = null
      // Still about to end? A pause or a stall since then changes the plan.
      if (el !== this.active || el.paused || (el.duration - el.currentTime) * 1000 > HANDOVER_LEAD_MS * 4) return
      if (this.step(1)) {
        this.startIncoming(HANDOVER_TAIL_MS)
        this.emit()
      }
    }, left - HANDOVER_LEAD_MS)
  }

  private cancelHandover() {
    if (this.handover) clearTimeout(this.handover)
    this.handover = null
  }

  /** Drop everything in flight: a fade, a planned handover, a reconnect. */
  private settle() {
    this.cancelHandover()
    this.cancelRetry()
    this.stopFade()
  }

  private finishFade() {
    if (!this.fading) return
    const { el } = this.fading
    this.fading = null
    el.pause()
    this.mixer?.setGain(el, 1)
    this.preloadNext()
  }

  /** End a crossfade early: drop the outgoing track and bring the new one to full level. */
  private stopFade() {
    if (!this.fading) return
    clearTimeout(this.fading.timer)
    const { el } = this.fading
    this.fading = null
    el.pause()
    this.mixer?.setGain(el, 1)
    this.mixer?.setGain(this.active, 1)
  }

  /**
   * Pause when the current song ends, once (sleep timer). The next song is
   * lined up, ready to play.
   */
  setStopAfterCurrent(on: boolean) {
    this.stopAfterCurrent = on
    if (on) this.cancelHandover()
    this.emit()
  }

  private finishForNow() {
    this.stopAfterCurrent = false
    this.playing = false
    if (this.step(1)) this.loadCurrent(false)
    else {
      this.settle()
      this.emit()
    }
  }

  /** Fade the music out over `ms`, pause, and put the level back (sleep timer). */
  fadeOutAndPause(ms: number) {
    this.ramp('trim', this.trim, 0, ms, (v) => (this.trim = v), () => {
      this.pause()
      this.trim = 1
      this.applyVolume()
    })
  }

  /** Give up on a fade started by fadeOutAndPause. */
  cancelFadeOut() {
    this.stopRamp('trim')
    this.trim = 1
    this.applyVolume()
  }

  /** Even out loudness between songs, using the gains from setTrackGain. */
  setNormalize(on: boolean) {
    this.normalize = on
    this.applyVolume()
  }

  /** The gain (dB) that brings a song to the common level. */
  setTrackGain(trackId: string, db: number) {
    if (this.gains.get(trackId) === db) return
    const playingNow = this.playing && this.loaded.get(this.active) === trackId
    const from = this.gainFactor(trackId)
    this.gains.set(trackId, db)
    const to = this.gainFactor(trackId)
    if (!playingNow || from === to) {
      this.applyVolume()
      return
    }
    // It arrived while the song plays: ease into it rather than jump.
    this.easing = { id: trackId, factor: from }
    this.ramp('gain', from, to, GAIN_RAMP_MS, (v) => (this.easing = { id: trackId, factor: v }), () => {
      this.easing = null
      this.applyVolume()
    })
  }

  private easing: { id: string; factor: number } | null = null

  private gainFactor(trackId: string | undefined): number {
    if (!this.normalize || trackId === undefined) return 1
    if (this.easing?.id === trackId) return this.easing.factor
    const db = this.gains.get(trackId)
    return db === undefined ? 1 : Math.pow(10, db / 20)
  }

  private applyVolume() {
    for (const el of [this.active, this.preload]) {
      const v = this.volume * this.gainFactor(this.loaded.get(el)) * this.duck * this.trim
      el.volume = Math.min(1, Math.max(0, v))
    }
  }

  private ramp(key: string, from: number, to: number, ms: number, set: (v: number) => void, done: () => void) {
    this.stopRamp(key)
    const start = Date.now()
    this.ramps.set(
      key,
      setInterval(() => {
        const t = Math.min(1, (Date.now() - start) / Math.max(1, ms))
        set(from + (to - from) * t)
        this.applyVolume()
        if (t >= 1) {
          this.stopRamp(key)
          done()
        }
      }, RAMP_STEP_MS),
    )
  }

  private stopRamp(key: string) {
    const timer = this.ramps.get(key)
    if (timer) clearInterval(timer)
    this.ramps.delete(key)
  }

  /**
   * Play a short voice line (the DJ) over the music, lowering the music while
   * it plays and bringing it back after. Resolves when the line ends, fails,
   * or is cut off by pause() or another line. Never touches the queue.
   */
  speak(src: string, opts: SpeakOptions = {}): Promise<void> {
    this.line?.finish()
    const duckTo = Math.min(1, Math.max(0, opts.duckTo ?? DUCK_TO))
    const mixed = this.route(true)
    const mixer = mixed ? this.mixer : null
    if (!this.voice) {
      this.voice = this.factory()
      if (mixer) mixer.connect(this.voice, 'voice')
    }
    const voice = this.voice
    voice.volume = this.volume

    // Lower the music: on the bus when mixed, else on the elements themselves
    // (the fallback does nothing on iOS, which ignores element volume).
    if (mixer) mixer.duckMusic(duckTo, DUCK_DOWN_MS)
    else {
      this.duck = duckTo
      this.applyVolume()
    }

    return new Promise<void>((resolve) => {
      const finish = () => {
        if (this.line !== line) return
        this.line = null
        voice.removeEventListener('ended', finish)
        voice.removeEventListener('error', finish)
        voice.pause()
        if (mixer) mixer.duckMusic(1, DUCK_UP_MS)
        else {
          this.duck = 1
          this.applyVolume()
        }
        this.emit()
        resolve()
      }
      const line = { finish }
      this.line = line
      voice.addEventListener('ended', finish)
      voice.addEventListener('error', finish)
      voice.src = src
      voice.currentTime = 0
      void voice.play()
      this.emit()
    })
  }

  setVolume(v: number) {
    this.volume = Math.min(1, Math.max(0, v))
    this.applyVolume()
    if (this.voice) this.voice.volume = this.volume
    this.emit()
  }

  /** The part of the state worth keeping across a reload. */
  snapshot(): PlayerSnapshot {
    return {
      queue: this.q.items,
      index: this.q.index,
      positionMs: this.currentTimeMs,
      volume: this.volume,
      shuffle: this.shuffle,
      repeat: this.repeat,
    }
  }

  toggleShuffle() {
    this.shuffle = !this.shuffle
    this.changeQueue(this.shuffle ? shuffleQueue(this.q) : unshuffleQueue(this.q))
    this.emit()
  }

  cycleRepeat() {
    this.repeat = this.repeat === 'off' ? 'all' : this.repeat === 'all' ? 'one' : 'off'
    this.cancelHandover()
    this.preloadNext()
    this.emit()
  }
}

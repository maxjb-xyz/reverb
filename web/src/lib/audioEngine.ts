import type { Track } from './types'
import { streamUrl } from './libraryApi'
import { createWebAudioMixer, type Mixer } from './audioMixer'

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
  addEventListener(type: string, cb: () => void): void
  removeEventListener(type: string, cb: () => void): void
}

export interface PlayerState {
  queue: Track[]
  index: number
  current: Track | null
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

/** What survives a reload: enough to put the player back where it was, paused. */
export interface PlayerSnapshot {
  queue: Track[]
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

  private queue: Track[] = []
  private index = -1
  private playing = false
  private currentTimeMs = 0
  private durationMs = 0
  private bufferedMs = 0
  private volume = 1
  private shuffle = false
  private repeat: RepeatMode = 'off'

  // shuffle order: a permutation of queue indices; shufflePos points into it.
  private shuffleOrder: number[] = []
  private shufflePos = -1

  // stream-error recovery
  private consecutiveErrors = 0
  private repeatOneReloadAttempted = false

  // Position to resume from once a restored track is first loaded (see restore()).
  private resumeAtMs = 0
  private pendingRestore = false

  // Crossfade. The mixer is made the first time it is needed (undefined until
  // then, null if the browser has no Web Audio). `fading` is the outgoing
  // element while a crossfade runs.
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
    'error',
  ] as const

  private handler(type: (typeof AudioEngine.EVENTS)[number]): () => void {
    switch (type) {
      case 'ended':
        return this.onEnded
      case 'play':
      case 'pause':
        return this.onPlayState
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
    this.currentTimeMs = Math.round((this.active.currentTime || 0) * 1000)
    this.durationMs = Number.isFinite(this.active.duration)
      ? Math.round((this.active.duration || 0) * 1000)
      : this.durationMs
    const b = this.active.buffered
    if (b && b.length > 0) {
      this.bufferedMs = Math.round(b.end(b.length - 1) * 1000)
    }
    if (this.shouldCrossfade()) this.startCrossfade()
    this.emit()
  }

  private onPlayState = () => {
    this.playing = !this.active.paused
    if (!this.active.paused) {
      // Successful play: reset error counters so isolated dead tracks don't accumulate
      this.consecutiveErrors = 0
      this.repeatOneReloadAttempted = false
    }
    this.emit()
  }

  private onError = () => {
    if (this.repeat === 'one') {
      // Attempt ONE reload on the pinned track. If the reload itself fires another error,
      // stop — never skip off the pinned track under repeat-one.
      if (!this.repeatOneReloadAttempted) {
        this.repeatOneReloadAttempted = true
        this.active.currentTime = 0
        void this.active.play()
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

  private onEnded = () => {
    if (this.repeat === 'one') {
      this.active.currentTime = 0
      void this.active.play()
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
      queue: [...this.queue],
      index: this.index,
      current: this.index >= 0 && this.index < this.queue.length ? this.queue[this.index] : null,
      playing: this.playing,
      currentTimeMs: this.currentTimeMs,
      durationMs: this.durationMs,
      bufferedMs: this.bufferedMs,
      volume: this.volume,
      shuffle: this.shuffle,
      repeat: this.repeat,
      crossfadeMs: this.crossfadeMs,
      speaking: this.line !== null,
    }
  }

  private emit() {
    const s = this.getState()
    this.listeners.forEach((cb) => cb(s))
  }

  setQueue(tracks: Track[], startIndex = 0) {
    this.queue = tracks.slice()
    this.index = tracks.length ? Math.min(Math.max(startIndex, 0), tracks.length - 1) : -1
    this.rebuildShuffle()
    this.emit()
  }

  /**
   * Put a saved session back, paused. Nothing is fetched until the listener
   * presses play: the track is only loaded then, and starts from the saved
   * position. Ignored if something is already queued.
   */
  restore(snap: PlayerSnapshot) {
    if (this.queue.length > 0 || snap.queue.length === 0) return
    this.queue = snap.queue.slice()
    this.index = Math.min(Math.max(snap.index, 0), this.queue.length - 1)
    this.shuffle = snap.shuffle
    this.repeat = snap.repeat
    this.volume = Math.min(1, Math.max(0, snap.volume))
    this.active.volume = this.volume
    this.preload.volume = this.volume
    this.rebuildShuffle()
    const current = this.queue[this.index]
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
    this.stopFade()
    this.active.pause()
    this.playing = false
    this.bufferedMs = 0
    this.queue = []
    this.index = -1
    this.pendingRestore = false
    this.resumeAtMs = 0
    if (snap.queue.length === 0) {
      this.currentTimeMs = 0
      this.durationMs = 0
      this.shuffle = snap.shuffle
      this.repeat = snap.repeat
      this.rebuildShuffle()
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

  enqueue(track: Track) {
    this.queue = [...this.queue, track]
    if (this.index === -1) this.index = 0
    this.rebuildShuffle()
    this.emit()
  }

  removeAt(i: number) {
    if (i < 0 || i >= this.queue.length) return
    const wasCurrent = i === this.index
    this.queue = this.queue.filter((_, idx) => idx !== i)
    if (i < this.index) this.index--
    if (this.index >= this.queue.length) this.index = this.queue.length - 1
    this.rebuildShuffle()
    if (wasCurrent) this.loadCurrent(this.playing)
    this.emit()
  }

  moveItem(from: number, to: number) {
    if (from < 0 || from >= this.queue.length || to < 0 || to >= this.queue.length) return
    const currentId = this.index >= 0 ? this.queue[this.index]?.id : null
    const q = this.queue.slice()
    const [item] = q.splice(from, 1)
    q.splice(to, 0, item)
    this.queue = q
    if (currentId) {
      this.index = q.findIndex((t) => t.id === currentId)
    }
    this.rebuildShuffle()
    this.emit()
  }

  private loadCurrent(autoplay: boolean, resume = false) {
    this.stopFade()
    const t = this.getState().current
    if (!t) {
      this.playing = false
      this.emit()
      return
    }
    this.active.src = this.resolveSrc(t)
    this.active.load()
    // A restored session resumes where it stopped; every other load starts at 0.
    // Only play() resumes; skipping or picking another track drops the saved position.
    const resumeAt = resume ? this.resumeAtMs : 0
    this.resumeAtMs = 0
    this.pendingRestore = false
    this.currentTimeMs = resumeAt
    if (resumeAt > 0) this.active.currentTime = resumeAt / 1000
    if (autoplay) {
      this.route()
      this.startActive()
      this.playing = true
    }
    this.preloadNext()
    this.emit()
  }

  private preloadNext() {
    // The outgoing track is still on `preload` while a crossfade runs.
    if (this.fading) return
    const ni = this.peekNextIndex()
    if (ni < 0 || ni >= this.queue.length) return
    this.preload.src = this.resolveSrc(this.queue[ni])
    this.preload.load()
  }

  /**
   * The source for a track has changed (another streaming quality). The current
   * song plays on; the next one is fetched again from its new source.
   */
  refreshPreload() {
    if (this.index >= 0 && !this.pendingRestore) this.preloadNext()
  }

  /**
   * Start the active element. A browser that blocks autoplay (no tap on this
   * page yet, e.g. playback moved here from another device) rejects play();
   * then the player shows paused instead of pretending to play.
   */
  private startActive() {
    const el = this.active
    const p = el.play() as Promise<void> | undefined
    if (p && typeof p.catch === 'function') {
      p.catch((err: unknown) => {
        if ((err as { name?: string } | null)?.name === 'NotAllowedError' && el === this.active && this.playing) {
          this.playing = false
          this.emit()
        }
      })
    }
  }

  play() {
    if (this.index < 0 && this.queue.length) this.index = 0
    if (this.getState().current) {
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
    this.stopFade()
    this.active.pause()
    this.playing = false
    this.emit()
  }

  toggle() {
    if (this.playing) this.pause()
    else this.play()
  }

  private rebuildShuffle() {
    if (!this.shuffle) {
      this.shuffleOrder = []
      this.shufflePos = -1
      return
    }
    const idxs = this.queue.map((_, i) => i)
    // Fisher-Yates shuffle
    for (let i = idxs.length - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1))
      ;[idxs[i], idxs[j]] = [idxs[j], idxs[i]]
    }
    // ensure current track is first in the shuffle cycle
    if (this.index >= 0) {
      const at = idxs.indexOf(this.index)
      if (at > 0) [idxs[0], idxs[at]] = [idxs[at], idxs[0]]
    }
    this.shuffleOrder = idxs
    this.shufflePos = 0
  }

  private peekNextIndex(): number {
    if (this.queue.length === 0) return -1
    if (this.shuffle) {
      const np = this.shufflePos + 1
      if (np < this.shuffleOrder.length) return this.shuffleOrder[np]
      if (this.repeat === 'all') return this.shuffleOrder[0]
      return -1
    }
    const ni = this.index + 1
    if (ni < this.queue.length) return ni
    if (this.repeat === 'all') return 0
    return -1
  }

  /**
   * Move the queue position one step without loading anything. False when
   * there is nowhere to go (end of the queue with repeat off).
   */
  private step(dir: 1 | -1): boolean {
    if (this.queue.length === 0) return false
    if (this.shuffle) {
      let np = this.shufflePos + dir
      if (np >= this.shuffleOrder.length) {
        if (this.repeat === 'all') np = 0
        else return false
      }
      if (np < 0) np = 0
      this.shufflePos = np
      this.index = this.shuffleOrder[np]
      return true
    }
    let ni = this.index + dir
    if (ni >= this.queue.length) {
      if (this.repeat === 'all') ni = 0
      else return false
    }
    if (ni < 0) ni = 0
    this.index = ni
    return true
  }

  private advance(dir: 1 | -1, fromEnded = false) {
    if (this.queue.length === 0) return
    if (!this.step(dir)) {
      if (fromEnded) {
        this.playing = false
        this.emit()
      }
      return
    }
    this.loadCurrent(this.playing || fromEnded)
  }

  playAt(index: number) {
    if (this.queue.length === 0 || index < 0 || index >= this.queue.length) return
    this.index = index
    if (this.shuffle) {
      // Align shufflePos so next/prev stay coherent from this index.
      const pos = this.shuffleOrder.indexOf(index)
      this.shufflePos = pos >= 0 ? pos : 0
    }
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
    this.active.currentTime = clamped / 1000
    this.currentTimeMs = clamped
    this.emit()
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
    if (this.repeat === 'one' || !this.routed || !this.mixer) return false
    if (this.durationMs < this.crossfadeMs * 2) return false
    const left = this.durationMs - this.currentTimeMs
    if (left > this.crossfadeMs || left <= 0) return false
    return this.peekNextIndex() >= 0
  }

  /** Start the next track on the other element and fade between the two. */
  private startCrossfade() {
    const mixer = this.mixer
    if (!mixer) return
    const ms = Math.min(this.crossfadeMs, this.durationMs - this.currentTimeMs)
    if (!this.step(1)) return
    const next = this.queue[this.index]
    const outgoing = this.active
    const incoming = this.preload
    const src = this.resolveSrc(next)
    if (incoming.src !== src) {
      incoming.src = src
      incoming.load()
    }
    this.unbind(outgoing)
    this.active = incoming
    this.preload = outgoing
    this.bind(incoming)

    incoming.volume = this.volume
    incoming.currentTime = 0
    mixer.setGain(incoming, 0)
    void incoming.play()
    mixer.fade(incoming, 0, 1, ms)
    mixer.fade(outgoing, 1, 0, ms)

    this.currentTimeMs = 0
    this.durationMs = next.durationMs || 0
    this.bufferedMs = 0
    this.fading = { el: outgoing, timer: setTimeout(() => this.finishFade(), ms) }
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
      this.active.volume = this.volume * duckTo
      this.preload.volume = this.volume * duckTo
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
          this.active.volume = this.volume
          this.preload.volume = this.volume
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
    this.active.volume = this.volume
    this.preload.volume = this.volume
    if (this.voice) this.voice.volume = this.volume
    this.emit()
  }

  /** The part of the state worth keeping across a reload. */
  snapshot(): PlayerSnapshot {
    return {
      queue: [...this.queue],
      index: this.index,
      positionMs: this.currentTimeMs,
      volume: this.volume,
      shuffle: this.shuffle,
      repeat: this.repeat,
    }
  }

  toggleShuffle() {
    this.shuffle = !this.shuffle
    this.rebuildShuffle()
    this.emit()
  }

  cycleRepeat() {
    this.repeat = this.repeat === 'off' ? 'all' : this.repeat === 'all' ? 'one' : 'off'
    this.emit()
  }
}

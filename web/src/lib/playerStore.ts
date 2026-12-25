import { create } from 'zustand'
import { AudioEngine, type PlayerState } from './audioEngine'
import { loadPlaybackPrefs, savePlaybackPrefs, type PlaybackPrefs } from './playbackPrefs'
import { streamSrc } from './streamSource'
import { useConnection } from './connection'
import { useOffline } from './offlineStore'
import type { Track } from './types'
import { contextFromPath, setPlayContext, type PlayContext } from './playContext'
import {
  attachEngine,
  isRemote,
  remotePlayerState,
  reportNow,
  sendCommand,
  useSession,
  type Command,
} from './playbackSession'

// Single imperative engine instance, living OUTSIDE React.
export const engine = new AudioEngine(undefined, streamSrc)
// Device-level playback preferences. Nothing is routed through Web Audio here:
// that waits for the first play, which is a user gesture.
engine.setCrossfade(loadPlaybackPrefs().crossfadeMs)
engine.setNormalize(loadPlaybackPrefs().normalize)
// Pick a dropped song up the moment the connection is back.
if (typeof window !== 'undefined') window.addEventListener('online', () => engine.reconnectNow())
// This tab is a device in the account's listening session.
attachEngine(engine)

interface PlayerActions {
  /**
   * Replace the queue and start playing. `context` says where the tracks came
   * from (radio, a DJ lane, a mix...); when omitted it is inferred from the
   * page the user pressed play on. Listens are stamped with it.
   */
  playTrackList(tracks: Track[], startIndex: number, context?: PlayContext): void
  /**
   * Play a whole album, playlist or mix from its Play button: from the top, or
   * from a random song when shuffle is on.
   */
  playAll(tracks: Track[], context?: PlayContext): void
  /** Play a whole list shuffled, turning shuffle on. */
  shuffleAll(tracks: Track[], context?: PlayContext): void
  /** Add to the very end of the queue (radio, downloads that just finished). */
  enqueue(t: Track): void
  /** Queue right after the current song. */
  playNext(tracks: Track[]): void
  /** Queue after songs already queued, before the rest of the album or playlist. */
  addToQueue(tracks: Track[]): void
  /** Drop the upcoming songs the listener queued. */
  clearQueued(): void
  removeAt(i: number): void
  moveItem(from: number, to: number): void
  jumpTo(index: number): void
  play(): void
  pause(): void
  toggle(): void
  next(): void
  prev(): void
  seekMs(ms: number): void
  setVolume(v: number): void
  toggleShuffle(): void
  cycleRepeat(): void
  /** Crossfade length in ms (0 = off); remembered on this device. */
  setCrossfade(ms: number): void
  /** Change playback preferences; remembered on this device. */
  setPrefs(p: Partial<PlaybackPrefs>): void
}

export type PlayerStore = PlayerState & PlayerActions

// While another device is active, the player shows its state and every action
// becomes a command for it. Otherwise the local engine plays as always.
function viewState(): PlayerState {
  const local = engine.getState()
  return isRemote() ? remotePlayerState(local) : local
}

// Without a connection only saved songs can play, so a list is cut down to
// those rather than stopping at the first one that isn't there.
function reachable(tracks: Track[], index: number): { tracks: Track[]; index: number } {
  if (useConnection.getState().online) return { tracks, index }
  const { saved } = useOffline.getState()
  const keep = tracks.filter((t) => saved[t.id] !== undefined)
  if (keep.length === 0) return { tracks, index }
  const before = tracks.slice(0, index).filter((t) => saved[t.id] !== undefined).length
  return { tracks: keep, index: Math.min(before, keep.length - 1) }
}

// local runs `fn` on this device, or sends `cmd` to the active device.
function route(cmd: Command, fn: () => void) {
  if (isRemote()) sendCommand(cmd)
  else fn()
}

export const usePlayer = create<PlayerStore>((set, get) => {
  // Mirror the engine into the store, unless a remote device is shown.
  engine.subscribe((s) => {
    if (!isRemote()) set(s)
  })
  // Follow the session: switch views and keep the remote position ticking.
  let ticker: ReturnType<typeof setInterval> | null = null
  const syncTicker = () => {
    const want = isRemote() && !!useSession.getState().remote?.playing
    if (want && !ticker) {
      ticker = setInterval(() => set(viewState()), 500)
    } else if (!want && ticker) {
      clearInterval(ticker)
      ticker = null
    }
  }
  useSession.subscribe(() => {
    set(viewState())
    syncTicker()
  })
  return {
    ...engine.getState(),
    playTrackList: (tracks, startIndex, context) => {
      const ctx = context ?? contextFromPath(typeof window === 'undefined' ? '/' : window.location.pathname)
      if (isRemote()) {
        sendCommand({ action: 'playTracks', tracks, index: startIndex, context: ctx })
        return
      }
      setPlayContext(ctx)
      const reach = reachable(tracks, startIndex)
      engine.playTrackList(reach.tracks, reach.index)
    },
    playAll: (tracks, context) => {
      if (tracks.length === 0) return
      get().playTrackList(tracks, get().shuffle ? Math.floor(Math.random() * tracks.length) : 0, context)
    },
    shuffleAll: (tracks, context) => {
      if (tracks.length === 0) return
      if (!get().shuffle) get().toggleShuffle()
      get().playTrackList(tracks, Math.floor(Math.random() * tracks.length), context)
    },
    playNext: (tracks) => route({ action: 'playNext', tracks }, () => engine.playNext(tracks)),
    addToQueue: (tracks) => route({ action: 'addToQueue', tracks }, () => engine.addToQueue(tracks)),
    clearQueued: () => route({ action: 'clearQueued' }, () => engine.clearQueued()),
    enqueue: (t) => route({ action: 'enqueue', track: t }, () => engine.enqueue(t)),
    removeAt: (i) => route({ action: 'removeAt', index: i }, () => engine.removeAt(i)),
    moveItem: (from, to) => route({ action: 'moveItem', from, to }, () => engine.moveItem(from, to)),
    jumpTo: (index) => route({ action: 'jumpTo', index }, () => engine.playAt(index)),
    play: () => route({ action: 'play' }, () => engine.play()),
    pause: () => route({ action: 'pause' }, () => engine.pause()),
    toggle: () => route({ action: 'toggle' }, () => engine.toggle()),
    next: () => route({ action: 'next' }, () => engine.next()),
    prev: () => route({ action: 'prev' }, () => engine.prev()),
    seekMs: (ms) =>
      route({ action: 'seek', positionMs: Math.max(0, Math.round(ms)) }, () => {
        engine.seekMs(ms)
        reportNow()
      }),
    setVolume: (v) => route({ action: 'setVolume', volume: Math.min(1, Math.max(0, v)) }, () => engine.setVolume(v)),
    toggleShuffle: () => route({ action: 'toggleShuffle' }, () => engine.toggleShuffle()),
    cycleRepeat: () => route({ action: 'cycleRepeat' }, () => engine.cycleRepeat()),
    setCrossfade: (ms) => {
      engine.setCrossfade(ms)
      savePlaybackPrefs({ ...loadPlaybackPrefs(), crossfadeMs: engine.getState().crossfadeMs })
    },
    setPrefs: (p) => {
      savePlaybackPrefs({ ...loadPlaybackPrefs(), ...p })
      if (p.normalize !== undefined) engine.setNormalize(p.normalize)
      if (p.crossfadeMs !== undefined) engine.setCrossfade(p.crossfadeMs)
    },
  }
})

import { create } from 'zustand'
import { engine, usePlayer } from './playerStore'
import { isRemote, useSession } from './playbackSession'

// The sleep timer: stop the music after a while, or when the song ends. It
// belongs to this tab. The end time is a wall-clock deadline checked on every
// tick and on every player update: background tabs slow timers down, but a
// playing element keeps reporting its position.
//
// While another device plays, the timer sends it a pause when the time comes,
// so this tab has to stay open. "End of this song" needs the local player and
// is not offered then.

export const SLEEP_MINUTES = [5, 10, 15, 30, 45, 60]

export interface SleepTimerState {
  mode: 'off' | 'time' | 'track'
  /** When to stop (unix ms), for mode 'time'. */
  endsAt: number
  /** Time left, for display. */
  remainingMs: number
}

const OFF: SleepTimerState = { mode: 'off', endsAt: 0, remainingMs: 0 }

export const useSleepTimer = create<SleepTimerState>(() => OFF)

let stopWatching: (() => void) | null = null

function check() {
  const s = useSleepTimer.getState()
  if (s.mode === 'track') {
    // The song ended, or playback moved to another device.
    if (isRemote()) cancelSleepTimer()
    else if (!engine.stopsAfterCurrent) reset()
    return
  }
  if (s.mode !== 'time') return
  const remainingMs = s.endsAt - Date.now()
  if (remainingMs > 0) {
    // The store only needs to change when the shown second does.
    if (Math.ceil(remainingMs / 1000) !== Math.ceil(s.remainingMs / 1000)) useSleepTimer.setState({ remainingMs })
    return
  }
  reset()
  if (!usePlayer.getState().playing) return
  if (isRemote()) usePlayer.getState().pause()
  else engine.fadeToPause()
}

function reset() {
  stopWatching?.()
  stopWatching = null
  useSleepTimer.setState(OFF)
}

function watch() {
  const tick = setInterval(check, 1000)
  const offEngine = engine.subscribe(check)
  const offSession = useSession.subscribe(check)
  document.addEventListener('visibilitychange', check)
  stopWatching = () => {
    clearInterval(tick)
    offEngine()
    offSession()
    document.removeEventListener('visibilitychange', check)
  }
}

/** Stop the music in `minutes`. Replaces a timer already running. */
export function startSleepTimer(minutes: number): void {
  cancelSleepTimer()
  const remainingMs = minutes * 60_000
  useSleepTimer.setState({ mode: 'time', endsAt: Date.now() + remainingMs, remainingMs })
  watch()
}

/** Stop when the song playing here ends. Does nothing while another device plays. */
export function sleepAtEndOfSong(): void {
  if (isRemote()) return
  cancelSleepTimer()
  engine.setStopAfterCurrent(true)
  useSleepTimer.setState({ mode: 'track', endsAt: 0, remainingMs: 0 })
  watch()
}

export function cancelSleepTimer(): void {
  engine.setStopAfterCurrent(false)
  engine.endSleepFade()
  reset()
}

/** "4:05", or "1:00:00" for an hour. Rounds up, so it never shows 0:00 early. */
export function formatRemaining(ms: number): string {
  const total = Math.max(0, Math.ceil(ms / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = String(total % 60).padStart(2, '0')
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${s}` : `${m}:${s}`
}

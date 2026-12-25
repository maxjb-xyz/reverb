import { create } from 'zustand'
import { engine, usePlayer } from './playerStore'
import { isRemote } from './playbackSession'

/** The music fades out over the last stretch of the timer. */
const FADE_MS = 10_000

interface SleepTimer {
  /** When the music stops (ms since epoch), or null. */
  endsAt: number | null
  /** Stop when the current song ends. */
  endOfSong: boolean
  startMinutes(min: number): void
  startEndOfSong(): void
  cancel(): void
}

let timer: ReturnType<typeof setTimeout> | null = null

function clear() {
  if (timer) clearTimeout(timer)
  timer = null
  engine.cancelFadeOut()
  engine.setStopAfterCurrent(false)
}

export const useSleepTimer = create<SleepTimer>((set) => ({
  endsAt: null,
  endOfSong: false,

  startMinutes: (min) => {
    clear()
    const ms = min * 60_000
    set({ endsAt: Date.now() + ms, endOfSong: false })
    timer = setTimeout(() => {
      // Another device is playing: it can be paused, not faded.
      if (!isRemote()) engine.fadeOutAndPause(FADE_MS)
      timer = setTimeout(() => {
        timer = null
        if (isRemote()) usePlayer.getState().pause()
        set({ endsAt: null })
      }, FADE_MS)
    }, ms - FADE_MS)
  },

  startEndOfSong: () => {
    clear()
    engine.setStopAfterCurrent(true)
    set({ endsAt: null, endOfSong: true })
  },

  cancel: () => {
    clear()
    set({ endsAt: null, endOfSong: false })
  },
}))

// The engine clears the flag once it has stopped.
engine.subscribe((s) => {
  if (useSleepTimer.getState().endOfSong && !s.stopAfterCurrent) useSleepTimer.setState({ endOfSong: false })
})

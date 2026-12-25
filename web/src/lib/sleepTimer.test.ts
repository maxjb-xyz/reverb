import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { engine } from './playerStore'
import { useSleepTimer } from './sleepTimer'

beforeEach(() => void vi.useFakeTimers())
afterEach(() => {
  useSleepTimer.getState().cancel()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('sleep timer', () => {
  it('fades out over the last ten seconds and then is off', () => {
    const fade = vi.spyOn(engine, 'fadeOutAndPause').mockImplementation(() => {})
    useSleepTimer.getState().startMinutes(5)
    vi.advanceTimersByTime(289_000)
    expect(fade).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1_000)
    expect(fade).toHaveBeenCalledWith(10_000)
    vi.advanceTimersByTime(10_000)
    expect(useSleepTimer.getState().endsAt).toBeNull()
  })

  it('cancelling stops it, and picking "after this song" replaces the clock', () => {
    const fade = vi.spyOn(engine, 'fadeOutAndPause').mockImplementation(() => {})
    useSleepTimer.getState().startMinutes(5)
    useSleepTimer.getState().startEndOfSong()
    expect(useSleepTimer.getState()).toMatchObject({ endsAt: null, endOfSong: true })
    useSleepTimer.getState().cancel()
    vi.advanceTimersByTime(600_000)
    expect(fade).not.toHaveBeenCalled()
    expect(engine.getState().stopAfterCurrent).toBe(false)
  })
})

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { makeTrack } from '../test/factories'
import { handlePlaybackFrame, resetPlaybackSession, setPlaybackTransport } from './playbackSession'
import { engine, usePlayer } from './playerStore'
import { cancelSleepTimer, formatRemaining, sleepAtEndOfSong, startSleepTimer, useSleepTimer } from './sleepTimer'

beforeEach(() => {
  vi.useFakeTimers()
  usePlayer.getState().playTrackList([makeTrack({ id: '1' }), makeTrack({ id: '2' })], 0)
})
afterEach(() => {
  cancelSleepTimer()
  resetPlaybackSession()
  usePlayer.getState().pause()
  vi.useRealTimers()
})

function remoteDevice(sent: unknown[]) {
  setPlaybackTransport((f) => sent.push(f))
  handlePlaybackFrame('playback.session', {
    devices: [{ id: 'phone', name: 'Pixel', kind: 'phone' }],
    activeDeviceId: 'phone',
    state: { queue: [makeTrack({ id: 'r' })], index: 0, positionMs: 0, playing: true, shuffle: false, repeat: 'off', volume: 1, updatedAt: Date.now() },
    serverTime: Date.now(),
  })
}

describe('sleep timer', () => {
  it('counts down, then fades out and pauses', () => {
    startSleepTimer(5)
    vi.advanceTimersByTime(60_000)
    expect(formatRemaining(useSleepTimer.getState().remainingMs)).toBe('4:00')
    vi.advanceTimersByTime(4 * 60_000)
    expect(useSleepTimer.getState().mode).toBe('off')
    expect(usePlayer.getState().playing).toBe(true) // fading
    vi.advanceTimersByTime(5000)
    expect(usePlayer.getState().playing).toBe(false)
  })

  it('goes by the clock when timers were held back', () => {
    startSleepTimer(10)
    vi.setSystemTime(Date.now() + 11 * 60_000) // no timer ran meanwhile
    engine.setVolume(0.9) // any player update is enough
    expect(useSleepTimer.getState().mode).toBe('off')
    vi.advanceTimersByTime(5000)
    expect(usePlayer.getState().playing).toBe(false)
  })

  it('can be cancelled, and a new one replaces the old', () => {
    startSleepTimer(5)
    startSleepTimer(30)
    vi.advanceTimersByTime(6 * 60_000)
    expect(useSleepTimer.getState().mode).toBe('time')
    cancelSleepTimer()
    vi.advanceTimersByTime(60 * 60_000)
    expect(usePlayer.getState().playing).toBe(true)
  })

  it('stops at the end of the song and then turns itself off', () => {
    sleepAtEndOfSong()
    expect(engine.stopsAfterCurrent).toBe(true)
    engine.setStopAfterCurrent(false) // what the engine does when the song ends
    engine.setVolume(0.8)
    expect(useSleepTimer.getState().mode).toBe('off')
    sleepAtEndOfSong()
    startSleepTimer(5) // choosing a time instead
    expect(engine.stopsAfterCurrent).toBe(false)
  })

  it('pauses the device that is playing', () => {
    const sent: unknown[] = []
    startSleepTimer(5)
    remoteDevice(sent)
    vi.advanceTimersByTime(5 * 60_000 + 1000)
    expect(sent).toContainEqual({ type: 'playback.command', payload: { action: 'pause' } })
  })

  it('drops "end of song" when another device takes over', () => {
    sleepAtEndOfSong()
    remoteDevice([])
    expect(useSleepTimer.getState().mode).toBe('off')
    expect(engine.stopsAfterCurrent).toBe(false)
    sleepAtEndOfSong()
    expect(useSleepTimer.getState().mode).toBe('off')
  })

  it('formats the time left', () => {
    expect(formatRemaining(60 * 60_000)).toBe('1:00:00')
    expect(formatRemaining(1)).toBe('0:01')
    expect(formatRemaining(-5)).toBe('0:00')
  })
})

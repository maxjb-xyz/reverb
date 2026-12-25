import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { PlayerState } from './audioEngine'
import { startLoudness } from './loudness'

function fakeEngine(ids: string[]) {
  let cb: (s: PlayerState) => void = () => {}
  const state = { queue: ids.map((id) => ({ id })), index: 0 } as unknown as PlayerState
  return {
    setTrackGain: vi.fn(),
    getState: () => state,
    subscribe: (f: (s: PlayerState) => void) => {
      cb = f
      f(state)
      return () => {}
    },
    move(index: number) {
      state.index = index
      cb(state)
    },
  }
}
const flush = () => vi.advanceTimersByTimeAsync(0)

beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

describe('startLoudness', () => {
  it('asks for the current and next songs once, and again for ones being measured', async () => {
    const e = fakeEngine(['a', 'b', 'c', 'd', 'e', 'f'])
    const fetchFn = vi
      .fn()
      .mockResolvedValueOnce({ gains: { a: -5, b: 2 }, pending: ['c'] })
      .mockResolvedValue({ gains: { c: -1 }, pending: [] })
    startLoudness(e, () => true, fetchFn)
    await flush()
    expect(fetchFn).toHaveBeenCalledWith(['a', 'b', 'c', 'd'])
    expect(e.setTrackGain.mock.calls).toEqual([['a', -5], ['b', 2]])
    await vi.advanceTimersByTimeAsync(4000)
    expect(fetchFn).toHaveBeenLastCalledWith(['c'])
    expect(e.setTrackGain).toHaveBeenLastCalledWith('c', -1)
    e.move(1) // only the newly upcoming song is unknown
    await flush()
    expect(fetchFn).toHaveBeenLastCalledWith(['e'])
  })

  it('gives up on a song that never gets measured', async () => {
    const e = fakeEngine(['a'])
    const fetchFn = vi.fn().mockResolvedValue({ gains: {}, pending: ['a'] })
    startLoudness(e, () => true, fetchFn)
    await vi.advanceTimersByTimeAsync(10 * 60_000)
    expect(fetchFn).toHaveBeenCalledTimes(10)
  })

  it('stays quiet when levelling is off', async () => {
    const fetchFn = vi.fn()
    startLoudness(fakeEngine(['a']), () => false, fetchFn)
    await flush()
    expect(fetchFn).not.toHaveBeenCalled()
  })
})

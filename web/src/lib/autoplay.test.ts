import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { PlayerState } from './audioEngine'
import { startAutoplay } from './autoplay'
import { getPlayContext, setPlayContext } from './playContext'
import { _resetRadio, currentStation } from './radio'
import type { Track } from './types'

const song = (id: string) => ({ id, title: id, artist: 'A' }) as Track
const station = { id: 'st-1', label: 'Song radio' }
const picks = (...ids: string[]) => ({
  station,
  items: ids.map((id) => ({ owned: true, track: song(id), reason: { kind: 'similar_artist' } })),
})

function fakeEngine(ids: string[], over: Partial<PlayerState> = {}) {
  const cbs = new Set<(s: PlayerState) => void>()
  let state = { queue: ids.map(song), index: 0, playing: true, repeat: 'off', ...over } as PlayerState
  const emit = () => cbs.forEach((f) => f(state))
  return {
    getState: () => state,
    enqueue: (t: Track) => {
      state = { ...state, queue: [...state.queue, t] }
      emit()
    },
    subscribe: (f: (s: PlayerState) => void) => {
      cbs.add(f)
      f(state)
      return () => cbs.delete(f)
    },
    set(p: Partial<PlayerState>) {
      state = { ...state, ...p }
      emit()
    },
    ids: () => state.queue.map((t) => t.id).join(' '),
  }
}
const tick = () => new Promise((r) => setTimeout(r, 0))

beforeEach(() => setPlayContext({ kind: 'album', id: 'al' }))
afterEach(() => _resetRadio())

describe('autoplay', () => {
  it('lines up similar songs near the end, then becomes a station', async () => {
    const e = fakeEngine(['a', 'b', 'c'])
    const fetchFn = vi.fn().mockResolvedValue(picks('x', 'y', 'b'))
    startAutoplay(e, () => true, fetchFn as never)
    await tick()
    expect(fetchFn).not.toHaveBeenCalled() // two songs left
    e.set({ index: 1 })
    await tick()
    expect(fetchFn).toHaveBeenCalledTimes(1)
    expect(fetchFn.mock.calls[0][0]).toMatchObject({ seed: { kind: 'track', id: 'c' }, exclude: ['a', 'b', 'c'] })
    expect(e.ids()).toBe('a b c x y') // no song twice
    e.set({ index: 2 })
    expect(getPlayContext().kind).toBe('album') // still the album
    e.set({ index: 3 })
    expect(getPlayContext()).toEqual({ kind: 'radio', id: 'st-1' })
    expect(currentStation()).toEqual(station)
    expect(fetchFn).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['repeat is on', { repeat: 'all' as const }, true, 'album'],
    ['nothing is playing', { playing: false }, true, 'album'],
    ['it is switched off', {}, false, 'album'],
    ['a station is playing', {}, true, 'radio'],
    ['the DJ is playing', {}, true, 'dj'],
  ])('stays out of the way when %s', async (_n, over, on, kind) => {
    setPlayContext({ kind })
    const fetchFn = vi.fn().mockResolvedValue(picks('x'))
    startAutoplay(fakeEngine(['a'], over), () => on, fetchFn as never)
    await tick()
    expect(fetchFn).not.toHaveBeenCalled()
  })

  it('drops its songs when the listener moved on while it was looking', async () => {
    const e = fakeEngine(['a'])
    let answer: (v: unknown) => void = () => {}
    startAutoplay(e, () => true, vi.fn().mockReturnValueOnce(new Promise((r) => (answer = r))) as never)
    e.set({ queue: [song('q1'), song('q2'), song('q3')] })
    answer(picks('x'))
    await tick()
    expect(e.ids()).toBe('q1 q2 q3')
  })

  it('does not keep asking when nothing similar exists or the server is away', async () => {
    const none = vi.fn().mockResolvedValue(picks())
    const e = fakeEngine(['a'])
    startAutoplay(e, () => true, none as never)
    await tick()
    e.set({})
    await tick()
    expect(none).toHaveBeenCalledTimes(1)
    const down = vi.fn().mockRejectedValue(new Error('offline'))
    const e2 = fakeEngine(['a'])
    startAutoplay(e2, () => true, down as never)
    await tick()
    e2.set({})
    await tick()
    expect(down).toHaveBeenCalledTimes(1)
  })
})

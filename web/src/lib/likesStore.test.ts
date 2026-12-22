import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import type { Like, LikeRef } from './likesApi'

const lookupLikes = vi.fn()
const putLike = vi.fn()
const deleteLike = vi.fn()
vi.mock('./likesApi', async (orig) => ({
  ...(await orig<typeof import('./likesApi')>()),
  lookupLikes: (...a: unknown[]) => lookupLikes(...a),
  putLike: (...a: unknown[]) => putLike(...a),
  deleteLike: (...a: unknown[]) => deleteLike(...a),
}))

import {
  applyLikesEvent, markUnliked, onLikesChanged, refreshLikes, resetLikes, seedLikes, setLiked, toggleLike, useLiked, useLikes,
} from './likesStore'
import { useToastStore } from './toastStore'

const song = (id: string): LikeRef => ({ kind: 'track', libraryId: id, title: `Song ${id}` })
const K = (id: string) => `track:library:${id}`
const value = (id: string) => useLikes.getState().liked[K(id)]
const settle = () => act(() => new Promise<void>((r) => setTimeout(r, 40)))
function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((a, b) => { resolve = a; reject = b })
  return { promise, resolve, reject }
}

beforeEach(() => {
  vi.clearAllMocks()
  resetLikes()
  useToastStore.setState({ toasts: [] })
  lookupLikes.mockResolvedValue({})
  putLike.mockImplementation((r: LikeRef) => Promise.resolve({ ...r, key: `key-${r.libraryId ?? r.externalId}`, likedAt: 1 }))
  deleteLike.mockResolvedValue(null)
})

describe('lookups', () => {
  it('asks for every heart of the moment in one request, and once each', async () => {
    lookupLikes.mockResolvedValue({ [K('b')]: 'trk_b' })
    const hooks = ['a', 'b', 'a'].map((id) => renderHook(() => useLiked(song(id))))
    await settle()
    expect(hooks.map((h) => h.result.current)).toEqual([false, true, false])
    expect(lookupLikes).toHaveBeenCalledTimes(1)
    expect(lookupLikes.mock.calls[0][0].map((i: { id: string }) => i.id)).toEqual([K('a'), K('b')])
    renderHook(() => useLiked(song('b')))
    await settle()
    expect(lookupLikes).toHaveBeenCalledTimes(1)
  })

  it('splits more than the server takes', async () => {
    for (let i = 0; i < 501; i++) renderHook(() => useLiked(song(String(i))))
    await settle()
    expect(lookupLikes.mock.calls.map((c) => c[0].length)).toEqual([500, 1])
  })

  it('stays empty when the lookup fails and asks again for the next heart', async () => {
    lookupLikes.mockRejectedValueOnce(new Error('503'))
    const h = renderHook(() => useLiked(song('a')))
    await settle()
    expect(h.result.current).toBe(false)
    lookupLikes.mockResolvedValue({ [K('a')]: 'trk_a' })
    renderHook(() => useLiked(song('a')))
    await settle()
    expect(h.result.current).toBe(true)
  })

  it('does not let a slow lookup overwrite a newer like', async () => {
    const slow = deferred<Record<string, string>>()
    lookupLikes.mockReturnValueOnce(slow.promise)
    renderHook(() => useLiked(song('a')))
    await settle()
    await act(() => setLiked(song('a'), true))
    await act(async () => slow.resolve({}))
    expect(value('a')).toBe('key-a')
  })
})

describe('toggle', () => {
  it('shows a like at once, then keeps the key from the server', async () => {
    const put = deferred<Like>()
    putLike.mockReturnValueOnce(put.promise)
    const done = toggleLike(song('a'))
    expect(value('a')).toBe('')
    put.resolve({ ...song('a'), key: 'trk_a', likedAt: 1 })
    await done
    expect(value('a')).toBe('trk_a')
    await toggleLike(song('a'))
    expect(deleteLike).toHaveBeenCalledWith('track', 'trk_a', 'a')
    expect(value('a')).toBeNull()
  })

  it('goes back and says so when a like or an unlike fails', async () => {
    putLike.mockRejectedValueOnce(new Error('x'))
    await toggleLike(song('a'))
    expect(value('a')).toBeNull()
    expect(useToastStore.getState().toasts.at(-1)).toMatchObject({ kind: 'error', message: expect.stringContaining('Song a') })
    await toggleLike(song('a'))
    deleteLike.mockRejectedValueOnce(new Error('x'))
    await toggleLike(song('a'))
    expect(value('a')).toBe('key-a')
    expect(useToastStore.getState().toasts).toHaveLength(2)
  })

  it('follows the last of several quick clicks, one request at a time', async () => {
    const put = deferred<Like>()
    putLike.mockReturnValueOnce(put.promise)
    void toggleLike(song('a'))
    const done = toggleLike(song('a'))
    expect(value('a')).toBeNull()
    expect(deleteLike).not.toHaveBeenCalled()
    put.resolve({ ...song('a'), key: 'trk_a', likedAt: 1 })
    await done
    expect(deleteLike).toHaveBeenCalledWith('track', 'trk_a', 'a')
    expect(value('a')).toBeNull()
  })

  it('asks again about the same song shown under another id', async () => {
    const ext: LikeRef = { kind: 'track', source: 'spotify', externalId: 'x1', title: 'Song a' }
    const h = renderHook(() => useLiked(ext))
    await settle()
    lookupLikes.mockResolvedValue({ 'track:spotify:x1': 'trk_a' })
    await act(() => setLiked(song('a'), true))
    await settle()
    expect(h.result.current).toBe(true)
  })

  it('drops an answer that arrives after sign-out', async () => {
    const put = deferred<Like>()
    putLike.mockReturnValueOnce(put.promise)
    const done = toggleLike(song('a'))
    resetLikes()
    put.resolve({ ...song('a'), key: 'trk_a', likedAt: 1 })
    await done
    expect(useLikes.getState().liked).toEqual({})
  })
})

describe('changes from elsewhere', () => {
  it('applies a like and an unlike', () => {
    const heard = vi.fn()
    const stop = onLikesChanged(heard)
    applyLikesEvent({ resync: false, changes: [{ kind: 'track', key: 'trk_a', liked: true, libraryId: 'a', source: 'spotify', externalId: 'x1' }] })
    expect(value('a')).toBe('trk_a')
    expect(useLikes.getState().liked['track:spotify:x1']).toBe('trk_a')
    // The unlike names only the key.
    applyLikesEvent({ resync: false, changes: [{ kind: 'track', key: 'trk_a', liked: false }] })
    expect(value('a')).toBeNull()
    expect(useLikes.getState().liked['track:spotify:x1']).toBeNull()
    expect(heard).toHaveBeenCalledTimes(2)
    stop()
    markUnliked(song('a'))
    expect(heard).toHaveBeenCalledTimes(2)
  })

  it('does not undo a click still on its way, and checks afterwards', async () => {
    renderHook(() => useLiked(song('a')))
    await settle()
    const put = deferred<Like>()
    putLike.mockReturnValueOnce(put.promise)
    const done = toggleLike(song('a'))
    applyLikesEvent({ resync: false, changes: [{ kind: 'track', key: 'trk_a', liked: false, libraryId: 'a' }] })
    expect(value('a')).toBe('')
    put.resolve({ ...song('a'), key: 'trk_a', likedAt: 1 })
    lookupLikes.mockResolvedValue({ [K('a')]: 'trk_a' })
    await act(() => done)
    await settle()
    expect(lookupLikes).toHaveBeenCalledTimes(2)
    expect(value('a')).toBe('trk_a')
  })

  it('asks again about what is on screen on a resync, and forgets the rest', async () => {
    seedLikes([{ ...song('old'), key: 'trk_old', likedAt: 1 }])
    const h = renderHook(() => useLiked(song('a')))
    await settle()
    lookupLikes.mockResolvedValue({ [K('a')]: 'trk_a' })
    act(() => refreshLikes())
    await settle()
    expect(h.result.current).toBe(true)
    expect(value('old')).toBeUndefined()
  })
})

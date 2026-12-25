import { beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from './api'
import { toggleLike, useLikes } from './likesStore'
import type { Track } from './types'

vi.mock('./api', () => ({ api: { get: vi.fn(), put: vi.fn(), del: vi.fn() } }))

const song = (id: string) => ({ id, title: `Song ${id}`, artist: 'A', durationMs: 1000 }) as Track
const ids = () => useLikes.getState().tracks?.map((t) => t.id)

beforeEach(() => {
  vi.resetAllMocks()
  useLikes.getState().reset()
})

describe('likes', () => {
  it('loads the list and knows songs by either id', async () => {
    vi.mocked(api.get).mockResolvedValue({ tracks: [{ ...song('a'), catalogId: 'trk_1', likedAt: 1 }] })
    await useLikes.getState().load()
    expect(ids()).toEqual(['a'])
    expect(useLikes.getState().ids.has('trk_1')).toBe(true)
  })

  it('shows a like at once, newest first, and saves it', async () => {
    vi.mocked(api.get).mockResolvedValue({ tracks: [{ ...song('a'), likedAt: 1 }] })
    await useLikes.getState().load()
    const saving = toggleLike(song('b'))
    expect(ids()).toEqual(['b', 'a'])
    await saving
    expect(api.put).toHaveBeenCalledWith('/likes', { tracks: [song('b')] })
  })

  it('takes a like back when it could not be saved', async () => {
    vi.mocked(api.get).mockResolvedValue({ tracks: [] })
    await useLikes.getState().load()
    vi.mocked(api.put).mockRejectedValue(new Error('offline'))
    await toggleLike(song('b'))
    expect(ids()).toEqual([])
    expect(useLikes.getState().ids.has('b')).toBe(false)
  })

  it('unlikes a song played by its catalog id', async () => {
    vi.mocked(api.get).mockResolvedValue({ tracks: [{ ...song('a'), catalogId: 'trk_1', likedAt: 1 }] })
    await useLikes.getState().load()
    await toggleLike(song('trk_1'))
    expect(ids()).toEqual([])
    expect(api.del).toHaveBeenCalledWith('/likes/trk_1')
  })

  it('likes many, skipping songs already liked', async () => {
    vi.mocked(api.get).mockResolvedValue({ tracks: [{ ...song('b'), likedAt: 1 }] })
    await useLikes.getState().load()
    await useLikes.getState().setLiked([song('a'), song('b'), song('c')], true)
    expect(ids()).toEqual(['a', 'c', 'b'])
    expect(api.put).toHaveBeenCalledWith('/likes', { tracks: [song('a'), song('c')] })
  })

  it('ignores a list that was fetched before a change', async () => {
    let answer: (v: unknown) => void = () => {}
    vi.mocked(api.get).mockReturnValue(new Promise((r) => (answer = r)))
    const loading = useLikes.getState().load()
    await toggleLike(song('b'))
    answer({ tracks: [] })
    await loading
    expect(useLikes.getState().ids.has('b')).toBe(true)
  })
})

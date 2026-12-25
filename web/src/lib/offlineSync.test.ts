import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useLikes } from './likesStore'
import { useOffline } from './offlineStore'
import { startOfflineSync } from './offlineSync'
import { testTrack as track } from './testTrack'

const get = vi.hoisted(() => vi.fn())
vi.mock('./api', async (orig) => ({ ...(await orig<typeof import('./api')>()), api: { get } }))

let stop = () => {}
const save = vi.fn()
beforeEach(() => {
  get.mockReset()
  save.mockReset()
  useLikes.setState({ tracks: null })
  useOffline.setState({ lists: {}, saveList: save })
})
afterEach(() => stop())

describe('offline sync', () => {
  it('follows likes, leaving out songs that left the library', () => {
    useOffline.setState({ lists: { likes: { key: 'likes', name: 'Liked Songs', trackIds: ['1'] } } })
    stop = startOfflineSync()
    expect(save).not.toHaveBeenCalled()
    useLikes.setState({ tracks: [{ ...track('2'), likedAt: 2 }, { ...track('3'), likedAt: 1, missing: true }, { ...track('1'), likedAt: 0 }] })
    expect(save).toHaveBeenCalledOnce()
    expect((save.mock.calls[0][1] as { id: string }[]).map((t) => t.id)).toEqual(['2', '1'])
  })

  it('brings a changed playlist up to date and leaves it alone when it is unreachable', async () => {
    useOffline.setState({ lists: { 'playlist:p': { key: 'playlist:p', name: 'P', trackIds: ['1'] }, 'album:x': { key: 'album:x', name: 'X', trackIds: ['9'] } } })
    get.mockImplementation(async (p: string) => {
      if (p === '/playlists/p') return { name: 'P', tracks: [{ libraryTrack: track('1') }, {}, { libraryTrack: track('2') }] }
      throw new TypeError('offline')
    })
    stop = startOfflineSync()
    await vi.waitFor(() => expect(get).toHaveBeenCalledWith('/album/library/x'))
    expect(save).toHaveBeenCalledOnce()
    expect(save.mock.calls[0][0]).toMatchObject({ key: 'playlist:p' })
  })
})

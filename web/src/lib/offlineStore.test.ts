import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { offlineUrl, startOffline, useOffline } from './offlineStore'
import { savePlaybackPrefs, usePlaybackPrefs } from './playbackPrefs'
import { streamSrc } from './streamSource'
import { testTrack as track } from './testTrack'

const stores = new Map<string, Map<string, Response>>()
const caches = {
  open: async (name: string) => {
    const m = stores.get(name) ?? new Map<string, Response>()
    stores.set(name, m)
    return {
      match: async (k: string) => m.get(k)?.clone(),
      put: async (k: string, r: Response) => void m.set(k, r),
      delete: async (k: string) => m.delete(k),
    }
  },
  delete: async (name: string) => stores.delete(name),
}
const audio = () => [...(stores.get('reverb-audio')?.keys() ?? [])]
const fetchMock = vi.fn<(url: string) => Promise<Response>>()
let stop = () => {}

beforeEach(() => {
  stores.clear()
  localStorage.clear()
  fetchMock.mockReset().mockImplementation(async (u) => (u.includes('/cover/') ? new Response('img') : new Response('12345')))
  vi.stubGlobal('caches', caches)
  vi.stubGlobal('fetch', fetchMock)
  Object.defineProperty(navigator, 'serviceWorker', { configurable: true, value: { controller: {} } })
  useOffline.setState({ supported: true })
  stop = startOffline('u1')
})
afterEach(() => {
  stop()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(navigator, 'serviceWorker')
  savePlaybackPrefs({ ...usePlaybackPrefs.getState(), quality: 'original', offlineQuality: 'original' })
})

const list = { key: 'album:a', name: 'A' }

describe('offline music', () => {
  it('saves a list, plays from the saved copy, and remembers it per user', async () => {
    useOffline.getState().saveList(list, [track('1'), track('2')])
    await vi.waitFor(() => expect(useOffline.getState().saved).toEqual({ 1: 5, 2: 5 }))
    expect(offlineUrl('1')).toBe('/offline/audio/1')
    expect(streamSrc(track('1'))).toBe('/offline/audio/1')
    expect(streamSrc(track('9'))).toBe('/api/v1/stream/9')
    stop()
    stop = startOffline('u2')
    expect(useOffline.getState().lists).toEqual({})
    stop()
    stop = startOffline('u1')
    expect(useOffline.getState().saved).toEqual({ 1: 5, 2: 5 })
  })

  it('streams when the service worker is not there to answer', async () => {
    useOffline.getState().saveList(list, [track('1')])
    await vi.waitFor(() => expect(useOffline.getState().saved['1']).toBe(5))
    Object.defineProperty(navigator, 'serviceWorker', { configurable: true, value: { controller: null } })
    expect(offlineUrl('1')).toBeNull()
  })

  it('removing a list deletes only songs no other list holds', async () => {
    const s = useOffline.getState()
    s.saveList(list, [track('1'), track('2')])
    s.saveList({ key: 'likes', name: 'Liked Songs' }, [track('2')])
    await vi.waitFor(() => expect(audio()).toHaveLength(2))
    await vi.waitFor(() => expect(Object.keys(useOffline.getState().saved)).toHaveLength(2))
    await s.removeList(list.key)
    expect(audio()).toEqual(['/offline/audio/2'])
    expect(Object.keys(useOffline.getState().saved)).toEqual(['2'])
  })

  it('asks for the chosen offline quality', async () => {
    savePlaybackPrefs({ ...usePlaybackPrefs.getState(), offlineQuality: 'normal' })
    useOffline.getState().saveList(list, [track('1')])
    await vi.waitFor(() => expect(useOffline.getState().saved['1']).toBe(5))
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/stream/1?maxBitRate=160&format=mp3')
  })

  it('stops with a reason when a song keeps failing, and tries again on request', async () => {
    fetchMock.mockImplementation(async () => new Response('', { status: 500 }))
    useOffline.getState().saveList(list, [track('1')])
    await vi.waitFor(() => expect(useOffline.getState().problem).toBe('failed'))
    expect(fetchMock).toHaveBeenCalledTimes(3)
    fetchMock.mockImplementation(async () => new Response('12345'))
    useOffline.getState().resume()
    await vi.waitFor(() => expect(useOffline.getState().saved['1']).toBe(5))
    expect(useOffline.getState().problem).toBeNull()
  })
})

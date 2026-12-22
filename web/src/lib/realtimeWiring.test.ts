import { describe, it, expect, beforeEach, vi } from 'vitest'
import { renderHook, act } from '@testing-library/react'
import { createElement, type ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useRealtime } from './realtimeWiring'
import { useDownloads } from './downloadStore'
import { useLibraryRevision } from './libraryRevisionStore'
import { useRequestStore } from './requestApi'
import { useNotificationStore } from './notificationApi'
import { fetchMe, useAuthStore } from './authStore'
import { useToastStore } from './toastStore'
import { useLikes } from './likesStore'
import type { WebSocketLike } from './realtime'
import type { Request } from './requestApi'
import type { Notification } from './notificationApi'

// Player spy: usePlayer((s) => s.playTrackList) must return our spy, and
// usePlayer.getState() must expose a controllable `current` plus `enqueue`.
const playTrackList = vi.fn()
const enqueue = vi.fn()
const playerState: { current: unknown } = { current: null }
function usePlayerImpl(sel: (s: { playTrackList: typeof playTrackList }) => unknown) {
  return sel({ playTrackList })
}
usePlayerImpl.getState = () => ({ current: playerState.current, enqueue, playTrackList })
vi.mock('./playerStore', () => ({
  usePlayer: usePlayerImpl,
}))

// downloadApi resync is stubbed (no real network).
vi.mock('./downloadApi', () => ({
  getDownloads: vi.fn(() => Promise.resolve([])),
  getQueueState: vi.fn(() => Promise.resolve({ paused: false })),
}))

// requestApi: mock only the API fetch functions; real store is kept.
// Typed via cast so mockResolvedValue receives the correct element type.
const mockGetMyRequests = vi.fn() as ReturnType<typeof vi.fn> & { mockResolvedValue(v: Request[]): void; mockReset(): void }
const mockGetAllRequests = vi.fn() as ReturnType<typeof vi.fn> & { mockResolvedValue(v: Request[]): void; mockReset(): void }
vi.mock('./requestApi', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./requestApi')>()
  return {
    ...actual,
    getMyRequests: () => (mockGetMyRequests as () => Promise<Request[]>)(),
    getAllRequests: (status?: string) => (mockGetAllRequests as (s?: string) => Promise<Request[]>)(status),
  }
})

// notificationApi: mock only the API fetch function; real store is kept.
type GetNotificationsResult = { notifications: Notification[]; unread: number }
const mockGetNotifications = vi.fn() as ReturnType<typeof vi.fn> & { mockResolvedValue(v: GetNotificationsResult): void; mockReset(): void }
vi.mock('./notificationApi', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./notificationApi')>()
  return {
    ...actual,
    getNotifications: () => (mockGetNotifications as () => Promise<GetNotificationsResult>)(),
  }
})

vi.mock('./authStore', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./authStore')>()),
  fetchMe: vi.fn(),
}))

// A controllable stub socket the test drives.
const sockets: StubSocket[] = []
class StubSocket implements WebSocketLike {
  onopen: (() => void) | null = null
  onmessage: ((ev: { data: string }) => void) | null = null
  onclose: ((ev?: { code: number }) => void) | null = null
  onerror: (() => void) | null = null
  closed = false
  url: string
  constructor(url: string) {
    this.url = url
    sockets.push(this)
  }
  close() {
    this.closed = true
    this.onclose?.()
  }
}

function frame(type: string, payload: unknown) {
  return { data: JSON.stringify({ type, payload }) }
}

describe('useRealtime', () => {
  let qc: QueryClient
  let invalidateSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    sockets.length = 0
    playTrackList.mockClear()
    enqueue.mockClear()
    playerState.current = null
    mockGetMyRequests.mockReset()
    mockGetAllRequests.mockReset()
    mockGetNotifications.mockReset()
    useDownloads.setState({ jobs: {} })
    useLibraryRevision.setState({ revision: 0 })
    useRequestStore.setState({ byId: {} })
    useNotificationStore.setState({ byId: {}, unread: 0 })
    useAuthStore.setState({ me: null, loading: false })
    useToastStore.setState({ toasts: [] })
    qc = new QueryClient()
    invalidateSpy = vi.spyOn(qc, 'invalidateQueries')
  })

  function wrapper({ children }: { children: ReactNode }) {
    return createElement(QueryClientProvider, { client: qc }, children)
  }

  it('refetches a playlist when it changes, and all of them after a reconnect', () => {
    vi.useFakeTimers()
    mockGetNotifications.mockResolvedValue({ notifications: [], unread: 0 })
    try {
      const { unmount } = renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
      act(() => sockets[0].onopen?.())
      expect(invalidateSpy).not.toHaveBeenCalled()
      act(() => sockets[0].onmessage?.(frame('playlist.changed', { playlistId: 'p1', change: 'songs' })))
      expect(invalidateSpy.mock.calls.map((c: unknown[]) => (c[0] as { queryKey: string[] }).queryKey)).toEqual([
        ['synced-playlists'], ['synced-playlist', 'p1'], ['playlist-sharing', 'p1'],
      ])
      invalidateSpy.mockClear()
      act(() => {
        sockets[0].onclose?.()
        vi.advanceTimersByTime(60_000)
      })
      act(() => sockets[1].onopen?.())
      expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['synced-playlists'] })
      expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['synced-playlist'] })
      unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('updates the store on progress, plays a play-when-ready completion, and invalidates', () => {
    // Seed a job started with playWhenReady so completion auto-plays.
    useDownloads.getState().upsert({
      id: 'j1', dedupKey: 'dk', status: 'running', progress: 0, downloaderName: 'spotdl',
      priority: 0, attempts: 0, source: 'spotify', externalId: 'sp1', playWhenReady: true,
      title: 'Song', artist: 'Artist', album: 'Album', createdAt: 1, startedAt: 0, finishedAt: 0,
    } as never)

    const { unmount } = renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]
    expect(s.url).toContain('/api/v1/ws')

    // A progress event patches the store.
    s.onmessage?.(frame('download.progress', { jobId: 'j1', dedupKey: 'dk', status: 'running', progress: 42, source: 'spotify', externalId: 'sp1' }))
    expect(useDownloads.getState().jobs['j1'].progress).toBe(42)

    // A completion event: store reflects completed + libraryTrackId, player auto-plays
    // (job had playWhenReady), and library + detail queries are invalidated.
    s.onmessage?.(frame('download.complete', { jobId: 'j1', dedupKey: 'dk', status: 'completed', progress: 100, source: 'spotify', externalId: 'sp1', libraryTrackId: 't9' }))
    expect(useDownloads.getState().jobs['j1'].status).toBe('completed')
    expect(useDownloads.getState().jobs['j1'].libraryTrackId).toBe('t9')
    expect(playTrackList).toHaveBeenCalledTimes(1)
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['library'] })
    // Detail-page query keys must also be invalidated so missing rows flip to playable.
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['album-detail'] })
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['artist-detail'] })
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['synced-playlist'] })

    // library.updated also invalidates (broad fallback even with empty IDs).
    invalidateSpy.mockClear()
    s.onmessage?.(frame('library.updated', { artistIds: [], albumIds: [] }))
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['library'] })
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['album-detail'] })
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['artist-detail'] })
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['synced-playlist'] })

    // library.indexed: only the server's lists have changed.
    invalidateSpy.mockClear()
    s.onmessage?.(frame('library.indexed', {}))
    expect(invalidateSpy.mock.calls).toEqual([[{ queryKey: ['library'] }]])

    // Unmount closes the socket.
    unmount()
    expect(s.closed).toBe(true)
  })

  it('bumps library revision on download.complete', () => {
    vi.useFakeTimers()
    try {
      useDownloads.getState().upsert({
        id: 'j3', dedupKey: 'dk3', status: 'running', progress: 0, downloaderName: 'spotdl',
        priority: 0, attempts: 0, source: 'spotify', externalId: 'sp3', playWhenReady: false,
        title: 'Song3', artist: 'Artist3', album: 'Album3', createdAt: 1, startedAt: 0, finishedAt: 0,
      } as never)

      renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
      const s = sockets[0]
      expect(useLibraryRevision.getState().revision).toBe(0)

      s.onmessage?.(frame('download.complete', { jobId: 'j3', dedupKey: 'dk3', status: 'completed', progress: 100, source: 'spotify', externalId: 'sp3', libraryTrackId: 't3' }))
      vi.advanceTimersByTime(300)
      expect(useLibraryRevision.getState().revision).toBe(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('bumps library revision on library.updated', () => {
    vi.useFakeTimers()
    try {
      renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
      const s = sockets[0]
      expect(useLibraryRevision.getState().revision).toBe(0)

      s.onmessage?.(frame('library.updated', { artistIds: [], albumIds: [] }))
      vi.advanceTimersByTime(300)
      expect(useLibraryRevision.getState().revision).toBe(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('does NOT auto-play a completion whose job had playWhenReady=false', () => {
    useDownloads.getState().upsert({
      id: 'j2', dedupKey: 'dk2', status: 'running', progress: 0, downloaderName: 'spotdl',
      priority: 0, attempts: 0, source: 'spotify', externalId: 'sp2', playWhenReady: false,
      title: 'Song2', artist: 'Artist2', album: 'Album2', createdAt: 1, startedAt: 0, finishedAt: 0,
    } as never)
    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    sockets[0].onmessage?.(frame('download.complete', { jobId: 'j2', dedupKey: 'dk2', status: 'completed', progress: 100, source: 'spotify', externalId: 'sp2', libraryTrackId: 't5' }))
    expect(playTrackList).not.toHaveBeenCalled()
  })

  it('enqueues (instead of auto-playing) and toasts when a play-when-ready completion arrives while a track is already loaded', () => {
    playerState.current = { id: 'now-playing' } as never
    useDownloads.getState().upsert({
      id: 'j4', dedupKey: 'dk4', status: 'running', progress: 0, downloaderName: 'spotdl',
      priority: 0, attempts: 0, source: 'spotify', externalId: 'sp4', playWhenReady: true,
      title: 'Song4', artist: 'Artist4', album: 'Album4', createdAt: 1, startedAt: 0, finishedAt: 0,
    } as never)

    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    sockets[0].onmessage?.(frame('download.complete', { jobId: 'j4', dedupKey: 'dk4', status: 'completed', progress: 100, source: 'spotify', externalId: 'sp4', libraryTrackId: 't4' }))

    expect(enqueue).toHaveBeenCalledTimes(1)
    expect(playTrackList).not.toHaveBeenCalled()
    const toasts = useToastStore.getState().toasts
    expect(toasts).toHaveLength(1)
    expect(toasts[0].kind).toBe('success')
    expect(toasts[0].message).toContain('Song4')
    expect(toasts[0].message).toContain('added to your queue')
  })

  it('handles download.queue (paused) and download.removed (drop jobs)', () => {
    useDownloads.setState({
      jobs: {
        x: { id: 'x', dedupKey: 'x', status: 'completed', progress: 100, downloaderName: 'spotdl', priority: 0, attempts: 0, source: 's', externalId: 'x', playWhenReady: false, createdAt: 1, startedAt: 0, finishedAt: 0 } as never,
      },
      paused: false,
    })
    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]

    s.onmessage?.(frame('download.queue', { paused: true }))
    expect(useDownloads.getState().paused).toBe(true)

    s.onmessage?.(frame('download.removed', { jobIds: ['x'] }))
    expect(useDownloads.getState().jobs['x']).toBeUndefined()
  })

  it('request.created upserts into the request store and emits no toast', () => {
    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]

    s.onmessage?.(frame('request.created', {
      request: { id: 'r1', requestedBy: 'u1', source: 'spotify', externalId: 'e1', title: 'Bones', artist: 'Imagine Dragons', status: 'pending', createdAt: 1 },
    }))

    expect(useRequestStore.getState().byId['r1']).toBeDefined()
    expect(useRequestStore.getState().byId['r1'].title).toBe('Bones')
    expect(useToastStore.getState().toasts).toHaveLength(0)
  })

  it('request.updated with status fulfilled upserts store and shows a success toast mentioning the title', () => {
    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]

    s.onmessage?.(frame('request.updated', {
      request: { id: 'r2', requestedBy: 'u1', source: 'spotify', externalId: 'e2', title: 'Bones', artist: 'Imagine Dragons', status: 'fulfilled', createdAt: 1 },
    }))

    expect(useRequestStore.getState().byId['r2']).toBeDefined()
    const toasts = useToastStore.getState().toasts
    expect(toasts).toHaveLength(1)
    expect(toasts[0].kind).toBe('success')
    expect(toasts[0].message).toContain('Bones')
    expect(toasts[0].message).toContain('added')
  })

  it('request.updated with status denied shows an error toast', () => {
    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]

    s.onmessage?.(frame('request.updated', {
      request: { id: 'r3', requestedBy: 'u1', source: 'spotify', externalId: 'e3', title: 'Bones', artist: 'Imagine Dragons', status: 'denied', createdAt: 1 },
    }))

    const toasts = useToastStore.getState().toasts
    expect(toasts).toHaveLength(1)
    expect(toasts[0].kind).toBe('error')
    expect(toasts[0].message).toContain('denied')
  })

  it('request.updated with status failed shows an error toast', () => {
    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]

    s.onmessage?.(frame('request.updated', {
      request: { id: 'r4', requestedBy: 'u1', source: 'spotify', externalId: 'e4', title: 'Bones', artist: 'Imagine Dragons', status: 'failed', createdAt: 1 },
    }))

    const toasts = useToastStore.getState().toasts
    expect(toasts).toHaveLength(1)
    expect(toasts[0].kind).toBe('error')
    expect(toasts[0].message).toContain('failed')
  })

  it('request.updated with status pending or approved emits no toast', () => {
    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]

    s.onmessage?.(frame('request.updated', {
      request: { id: 'r5', requestedBy: 'u1', source: 'spotify', externalId: 'e5', title: 'Bones', artist: 'Imagine Dragons', status: 'pending', createdAt: 1 },
    }))
    s.onmessage?.(frame('request.updated', {
      request: { id: 'r6', requestedBy: 'u1', source: 'spotify', externalId: 'e6', title: 'Bones', artist: 'Imagine Dragons', status: 'approved', createdAt: 1 },
    }))

    expect(useToastStore.getState().toasts).toHaveLength(0)
  })

  // --- onOpen request-store hydration ---

  it('onOpen: user with can("request") fetches getMyRequests and populates mine()', async () => {
    const myReq: Request = {
      id: 'req1', requestedBy: 'u42', source: 'spotify', externalId: 'e1',
      title: 'Bones', artist: 'Imagine Dragons', status: 'pending', createdAt: 1,
    }
    mockGetMyRequests.mockResolvedValue([myReq])
    mockGetAllRequests.mockResolvedValue([])
    mockGetNotifications.mockResolvedValue({ notifications: [], unread: 0 })

    // Set up a user who has the 'request' capability but NOT 'manage_requests'.
    useAuthStore.setState({
      me: { id: 'u42', username: 'alice', roleId: 'r1', roleName: 'User', isOwner: false, capabilities: ['request'], createdAt: 1 },
      loading: false,
    })

    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    // Trigger onOpen.
    await act(async () => {
      sockets[0].onopen?.()
      await Promise.resolve()
    })

    expect(mockGetMyRequests).toHaveBeenCalledTimes(1)
    expect(mockGetAllRequests).not.toHaveBeenCalled()
    // The request should now be in the store.
    expect(useRequestStore.getState().byId['req1']).toBeDefined()
    expect(useRequestStore.getState().mine('u42')).toHaveLength(1)
  })

  it('onOpen: user with both caps fetches getMyRequests + getAllRequests("pending") and populates both', async () => {
    const myReq: Request = {
      id: 'req2', requestedBy: 'u99', source: 'spotify', externalId: 'e2',
      title: 'Enemy', artist: 'Imagine Dragons', status: 'pending', createdAt: 2,
    }
    const queueReq: Request = {
      id: 'req3', requestedBy: 'u11', source: 'spotify', externalId: 'e3',
      title: 'Bones', artist: 'Imagine Dragons', status: 'pending', createdAt: 3,
    }
    mockGetMyRequests.mockResolvedValue([myReq])
    mockGetAllRequests.mockResolvedValue([queueReq])
    mockGetNotifications.mockResolvedValue({ notifications: [], unread: 0 })

    useAuthStore.setState({
      me: { id: 'u99', username: 'manager', roleId: 'r2', roleName: 'Manager', isOwner: false, capabilities: ['request', 'manage_requests'], createdAt: 1 },
      loading: false,
    })

    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    await act(async () => {
      sockets[0].onopen?.()
      await Promise.resolve()
    })

    expect(mockGetMyRequests).toHaveBeenCalledTimes(1)
    expect(mockGetAllRequests).toHaveBeenCalledWith('pending')
    // Both requests land in the store.
    expect(useRequestStore.getState().byId['req2']).toBeDefined()
    expect(useRequestStore.getState().byId['req3']).toBeDefined()
    expect(useRequestStore.getState().pending()).toHaveLength(2)
  })

  it('onOpen: user with neither cap fires no request fetches', async () => {
    mockGetMyRequests.mockResolvedValue([])
    mockGetAllRequests.mockResolvedValue([])
    mockGetNotifications.mockResolvedValue({ notifications: [], unread: 0 })

    useAuthStore.setState({
      me: { id: 'u7', username: 'noperms', roleId: 'r3', roleName: 'ReadOnly', isOwner: false, capabilities: [], createdAt: 1 },
      loading: false,
    })

    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    await act(async () => {
      sockets[0].onopen?.()
      await Promise.resolve()
    })

    expect(mockGetMyRequests).not.toHaveBeenCalled()
    expect(mockGetAllRequests).not.toHaveBeenCalled()
  })

  // --- onOpen notification hydration ---

  it('onOpen: getNotifications is always fetched and populates the notification store', async () => {
    const notif: Notification = {
      id: 'notif1',
      userId: 'u42',
      type: 'request.approved',
      title: 'Approved',
      body: 'Your request was approved',
      read: false,
      createdAt: 9000,
    }
    mockGetNotifications.mockResolvedValue({ notifications: [notif], unread: 1 })
    mockGetMyRequests.mockResolvedValue([])
    mockGetAllRequests.mockResolvedValue([])

    // Even a user with no special caps gets notifications hydrated
    useAuthStore.setState({
      me: { id: 'u42', username: 'alice', roleId: 'r1', roleName: 'User', isOwner: false, capabilities: [], createdAt: 1 },
      loading: false,
    })

    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    await act(async () => {
      sockets[0].onopen?.()
      await Promise.resolve()
    })

    expect(mockGetNotifications).toHaveBeenCalledTimes(1)
    expect(useNotificationStore.getState().byId['notif1']).toBeDefined()
    expect(useNotificationStore.getState().unread).toBe(1)
  })

  // --- notification WS event ---

  it('a notification WS frame calls add and makes the notification available in the store', async () => {
    mockGetNotifications.mockResolvedValue({ notifications: [], unread: 0 })

    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]

    const notif: Notification = {
      id: 'notif2',
      userId: 'u1',
      type: 'request.denied',
      title: 'Denied',
      body: 'Your request was denied',
      read: false,
      createdAt: 5000,
    }
    s.onmessage?.(frame('notification', { notification: notif }))

    expect(useNotificationStore.getState().byId['notif2']).toBeDefined()
    expect(useNotificationStore.getState().byId['notif2'].title).toBe('Denied')
    expect(useNotificationStore.getState().unread).toBe(1)
  })

  it('a new release notification refreshes the followed releases', () => {
    mockGetNotifications.mockResolvedValue({ notifications: [], unread: 0 })
    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const notif: Notification = { id: 'n9', userId: 'u1', type: 'new_release', title: 'New', body: 'Fresh', read: false, createdAt: 5000 }
    invalidateSpy.mockClear()
    sockets[0].onmessage?.(frame('notification', { notification: { ...notif, id: 'n8', type: 'request_denied' } }))
    expect(invalidateSpy).not.toHaveBeenCalled()
    sockets[0].onmessage?.(frame('notification', { notification: notif }))
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['library', 'following-releases'] })
  })

  it('a notification WS frame for a read notification does not bump unread', async () => {
    mockGetNotifications.mockResolvedValue({ notifications: [], unread: 0 })

    renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    const s = sockets[0]

    const notif: Notification = {
      id: 'notif3',
      userId: 'u1',
      type: 'request.approved',
      title: 'Approved',
      body: 'Your request was approved',
      read: true,
      createdAt: 5000,
    }
    s.onmessage?.(frame('notification', { notification: notif }))

    expect(useNotificationStore.getState().byId['notif3']).toBeDefined()
    expect(useNotificationStore.getState().unread).toBe(0)
  })

  describe('when the server closes the socket', () => {
    const original = window.location
    const reload = vi.fn()
    beforeEach(() => {
      reload.mockReset()
      Object.defineProperty(window, 'location', { configurable: true, value: { ...original, reload } })
      return () => Object.defineProperty(window, 'location', { configurable: true, value: original })
    })

    it('goes back to the login page when the session has ended', async () => {
      vi.mocked(fetchMe).mockResolvedValue(null)
      renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
      sockets[0].onclose?.({ code: 1008 })
      await vi.waitFor(() => expect(reload).toHaveBeenCalledTimes(1))
    })

    it('stays when another tab has signed in again, and on ordinary drops', async () => {
      vi.mocked(fetchMe).mockReset()
      vi.mocked(fetchMe).mockResolvedValue({ id: 'u1' } as never)
      renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
      sockets[0].onclose?.({ code: 1006 })
      expect(fetchMe).not.toHaveBeenCalled()
      sockets[0].onclose?.({ code: 1008 })
      await vi.waitFor(() => expect(fetchMe).toHaveBeenCalled())
      expect(reload).not.toHaveBeenCalled()
    })
  })

  it('follows likes from other devices and refreshes the lists', async () => {
    const { unmount } = renderHook(() => useRealtime((url) => new StubSocket(url)), { wrapper })
    act(() => {
      sockets[0].onmessage?.(frame('likes.changed', { resync: false, changes: [{ kind: 'track', key: 'trk_a', liked: true, libraryId: 'a' }] }))
    })
    expect(useLikes.getState().liked['track:library:a']).toBe('trk_a')
    await vi.waitFor(() => expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['likes'] }))
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['taste'] })
    unmount() // signed out
    expect(useLikes.getState().liked).toEqual({})
  })
})

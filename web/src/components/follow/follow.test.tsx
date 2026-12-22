import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { FollowButton } from './FollowButton'
import { FollowingView } from './FollowingView'
import { NewReleasesRow } from './NewReleasesRow'
import { FollowSettings } from '../account/FollowSettings'
import { useAuthStore } from '../../lib/authStore'
import { useDownloads } from '../../lib/downloadStore'
import { useRequestStore } from '../../lib/requestApi'
import { useToastStore } from '../../lib/toastStore'
import { releaseDateLabel, type FollowedRelease } from '../../lib/followApi'
import type { DownloadJob } from '../../lib/types'

type Handler = (body: unknown, url: URL) => unknown

let routes: Record<string, Handler>
let calls: { key: string; body: unknown; url: URL }[]

const called = (key: string) => calls.filter((c) => c.key === key)

beforeEach(() => {
  routes = {}
  calls = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: string, init?: RequestInit) => {
      const url = new URL(input, 'http://x')
      const key = `${init?.method ?? 'GET'} ${url.pathname.replace('/api/v1', '')}`
      const body = init?.body ? JSON.parse(String(init.body)) : undefined
      calls.push({ key, body, url })
      const h = routes[key]
      if (!h) return new Response('{"error":"down"}', { status: 503 })
      return new Response(JSON.stringify(h(body, url)), { status: 200 })
    }),
  )
  useDownloads.setState({ jobs: {} })
  useRequestStore.setState({ byId: {} })
  useToastStore.setState({ toasts: [] })
  asUser([])
})

function asUser(capabilities: string[]) {
  useAuthStore.setState({ can: (c: string) => capabilities.includes(c) } as never)
}

function Where() {
  const l = useLocation()
  return <div data-testid="where">{l.pathname + l.search}</div>
}

function wrap(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <Routes>
          <Route path="*" element={<>{ui}<Where /></>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

function release(over: Partial<FollowedRelease> = {}): FollowedRelease {
  return {
    source: 'deezer', externalId: '7', name: 'Fresh', artist: 'Zed', artistId: 'f1', kind: 'album',
    releaseDate: '2027-03-11', state: 'none', ownedCount: 0, totalTracks: 2, ...over,
  }
}

const withReleases = (...releases: FollowedRelease[]) => {
  routes['GET /following/releases'] = () => ({ releases })
}

describe('FollowButton', () => {
  it('follows, then unfollows by the followed artist id', async () => {
    let following = false
    routes['GET /following/status'] = () => (following ? { following, id: 'f1' } : { following })
    routes['POST /following'] = () => {
      following = true
      return { id: 'f1', name: 'Zed', followedAt: 1 }
    }
    routes['DELETE /following/f1'] = () => {
      following = false
      return { following }
    }
    wrap(<FollowButton source="deezer" id="1" name="Zed" />)
    const btn = await screen.findByRole('button', { name: 'Follow Zed' })
    await waitFor(() => expect(btn).toBeEnabled())
    expect(called('GET /following/status')[0].url.searchParams.get('name')).toBe('Zed')
    fireEvent.click(btn)
    const un = await screen.findByRole('button', { name: 'Unfollow Zed' })
    expect(called('POST /following')[0].body).toEqual({ source: 'deezer', externalId: '1' })
    await waitFor(() => expect(un).toBeEnabled())
    fireEvent.click(un)
    await screen.findByRole('button', { name: 'Follow Zed' })
    expect(called('DELETE /following/f1')).toHaveLength(1)
  })

  it('says so when following fails and stays on Follow', async () => {
    routes['GET /following/status'] = () => ({ following: false })
    wrap(<FollowButton source="deezer" id="1" name="Zed" />)
    const btn = await screen.findByRole('button', { name: 'Follow Zed' })
    await waitFor(() => expect(btn).toBeEnabled())
    fireEvent.click(btn)
    await waitFor(() => expect(useToastStore.getState().toasts[0]?.message).toBe("Couldn't follow Zed"))
    expect(screen.getByRole('button', { name: 'Follow Zed' })).toBeInTheDocument()
  })

  it('is hidden when the server has no following', async () => {
    wrap(<FollowButton source="deezer" id="1" name="Zed" />)
    await waitFor(() => expect(screen.queryByRole('button')).toBeNull())
  })
})

describe('NewReleasesRow', () => {
  it('is hidden without releases', async () => {
    withReleases()
    wrap(<NewReleasesRow />)
    await waitFor(() => expect(called('GET /following/releases')).toHaveLength(1))
    expect(screen.queryByTestId('new-releases-row')).toBeNull()
  })

  it('shows what is owned and opens the right album page', async () => {
    withReleases(release(), release({ externalId: '8', name: 'Mine', state: 'full', ownedCount: 2, libraryAlbumId: 'al-9' }))
    wrap(<NewReleasesRow />)
    expect(await screen.findByText('In your library')).toBeInTheDocument()
    expect(screen.getByText('Not in your library')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Fresh' }))
    expect(screen.getByTestId('where').textContent).toBe('/album/deezer/7')
    fireEvent.click(screen.getByRole('button', { name: 'Mine' }))
    expect(screen.getByTestId('where').textContent).toBe('/album/library/al-9')
  })

  it('downloads only on a press, only what is missing', async () => {
    asUser(['auto_approve', 'request'])
    withReleases(release({ state: 'partial', ownedCount: 1 }))
    const ref = { source: 'deezer', externalId: 't2', title: 'B', durationMs: 1 }
    routes['GET /album/deezer/7'] = () => ({ tracks: [{ state: 'full' }, { state: 'none', externalRef: ref }] })
    routes['POST /downloads/batch'] = () => [{ id: 'j1', source: 'deezer', externalId: 't2', status: 'queued', progress: 0 }]
    wrap(<NewReleasesRow />)
    const btn = await screen.findByRole('button', { name: 'Download Fresh' })
    expect(screen.queryByRole('button', { name: 'Request Fresh' })).toBeNull()
    expect(called('GET /album/deezer/7')).toHaveLength(0)
    fireEvent.click(btn)
    expect(await screen.findByText('Downloading…')).toBeInTheDocument()
    expect(called('POST /downloads/batch')[0].body).toEqual({ tracks: [ref] })
    useDownloads.getState().upsert({ id: 'j1', source: 'deezer', externalId: 't2', status: 'completed', progress: 100 } as DownloadJob)
    expect(await screen.findByText('Downloaded')).toBeInTheDocument()
  })

  it('reports a failed download', async () => {
    asUser(['auto_approve'])
    withReleases(release())
    wrap(<NewReleasesRow />)
    fireEvent.click(await screen.findByRole('button', { name: 'Download Fresh' }))
    await waitFor(() => expect(useToastStore.getState().toasts[0]?.message).toBe("Couldn't download Fresh"))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Download Fresh' })).toBeEnabled())
  })

  it('files a request when that is all the user may do', async () => {
    asUser(['request'])
    withReleases(release())
    routes['POST /requests'] = (b) => ({ ...(b as object), id: 'r1', status: 'pending' })
    wrap(<NewReleasesRow />)
    fireEvent.click(await screen.findByRole('button', { name: 'Request Fresh' }))
    expect(await screen.findByText('Requested')).toBeInTheDocument()
    expect(called('POST /requests')[0].body).toMatchObject({ kind: 'album', source: 'deezer', externalId: '7', artist: 'Zed', trackCount: 2 })
  })
})

describe('FollowingView', () => {
  it('lists artists, loads more and unfollows', async () => {
    routes['GET /following'] = (_, url) =>
      url.searchParams.get('offset') === '0'
        ? { artists: [{ id: 'f1', name: 'Abe', source: 'library', externalId: 'ar1', followedAt: 1 }], total: 2 }
        : { artists: [{ id: 'f2', name: 'Zed', followedAt: 1 }], total: 2 }
    routes['DELETE /following/f2'] = () => ({ following: false })
    wrap(<FollowingView query="" />)
    fireEvent.click(await screen.findByRole('button', { name: 'Show more' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Unfollow Zed' }))
    await waitFor(() => expect(called('DELETE /following/f2')).toHaveLength(1))
    expect(screen.queryByRole('button', { name: 'Show more' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Abe' }))
    expect(screen.getByTestId('where').textContent).toBe('/artist/library/ar1')
  })

  it('has empty, no match and error states', async () => {
    const { unmount } = wrap(<FollowingView query="" />)
    expect(await screen.findByText("Couldn't load the artists you follow")).toBeInTheDocument()
    unmount()
    routes['GET /following'] = () => ({ artists: [], total: 0 })
    const second = wrap(<FollowingView query="" />)
    expect(await screen.findByText("You don't follow anyone yet")).toBeInTheDocument()
    second.unmount()
    wrap(<FollowingView query="qq" />)
    expect(await screen.findByText('No matches')).toBeInTheDocument()
    expect(calls.at(-1)?.url.searchParams.get('q')).toBe('qq')
  })
})

describe('FollowSettings', () => {
  it('switches alerts off', async () => {
    let notify = true
    routes['GET /following/prefs'] = () => ({ notify })
    routes['PUT /following/prefs'] = (b) => {
      notify = (b as { notify: boolean }).notify
      return b
    }
    wrap(<FollowSettings />)
    expect(await screen.findByRole('tab', { name: 'On' })).toHaveAttribute('aria-selected', 'true')
    fireEvent.click(screen.getByRole('tab', { name: 'Off' }))
    await waitFor(() => expect(screen.getByRole('tab', { name: 'Off' })).toHaveAttribute('aria-selected', 'true'))
    expect(called('PUT /following/prefs')[0].body).toEqual({ notify: false })
  })
})

describe('releaseDateLabel', () => {
  it('keeps the day the source gave, whatever the time zone', () => {
    expect(releaseDateLabel('2027-03-11')).toMatch(/11/)
    expect(releaseDateLabel('2027-03')).toMatch(/mar/i)
    expect(releaseDateLabel('2027')).toBe('2027')
  })
})

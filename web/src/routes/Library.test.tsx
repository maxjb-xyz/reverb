import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { MemoryRouter, Routes, Route } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import Library from './Library'
import { fakeLibrary } from '../test/fakeLibrary'
import { makeTrack } from '../test/factories'
import { usePlayer } from '../lib/playerStore'
import type { Album, Artist } from '../lib/types'

// ------------------------------------------------------------------
// Helpers
// ------------------------------------------------------------------

function wrap(ui: React.ReactNode, entry = '/library') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 30_000 } } })
  return (
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[entry]}>
        {ui}
      </MemoryRouter>
    </QueryClientProvider>
  )
}

function wrapWithRoutes(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 30_000 } } })
  return (
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <Routes>
          <Route path="/" element={<>{ui}</>} />
          <Route path="/album/:source/:id" element={<div data-testid="album-page" />} />
          <Route path="/artist/:source/:id" element={<div data-testid="artist-page" />} />
          <Route path="/playlist/:id" element={<div data-testid="synced-playlist-page" />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  )
}

function makeSyncedPlaylist(overrides: Partial<SyncedPlaylist> = {}): SyncedPlaylist {
  return {
    id: 'sp1',
    name: 'Synced One',
    coverUrl: 'http://img/sp1.jpg',
    source: 'spotify',
    externalId: 'ext1',
    syncEnabled: true,
    syncIntervalSec: 3600,
    autoDownload: false,
    lastSyncedAt: 0,
    trackCount: 12,
    ...overrides,
  }
}

function makeAlbum(overrides: Partial<Album> = {}): Album {
  return {
    id: 'al1',
    name: 'Test Album',
    artistId: 'ar1',
    artist: 'Test Artist',
    coverArtId: '',
    year: 2021,
    songCount: 10,
    durationMs: 180000,
    tracks: [],
    ...overrides,
  }
}

function makeArtist(overrides: Partial<Artist> = {}): Artist {
  return {
    id: 'ar1',
    name: 'Test Artist',
    coverArtId: '',
    albumCount: 1,
    ...overrides,
  }
}

// ------------------------------------------------------------------
// Mocks
// ------------------------------------------------------------------

vi.mock('../lib/libraryApi', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/libraryApi')>()
  return {
    ...actual,
    useLibraryStatus: vi.fn(),
    coverUrl: vi.fn((id: string) => `/api/v1/cover/${id}`),
  }
})

vi.mock('../lib/syncedPlaylistApi', () => ({
  useSyncedPlaylists: vi.fn(),
}))

import { useSyncedPlaylists } from '../lib/syncedPlaylistApi'
import type { SyncedPlaylist } from '../lib/types'

// ------------------------------------------------------------------
// Suites
// ------------------------------------------------------------------

let lib: ReturnType<typeof fakeLibrary>
afterEach(() => vi.unstubAllGlobals())

describe('Library page', () => {
  beforeEach(async () => {
    const { useLibraryStatus } = await import('../lib/libraryApi')
    lib = fakeLibrary()
    vi.mocked(useLibraryStatus).mockReturnValue({ data: { mode: 'built-in', state: 'ready' }, isLoading: false, error: null } as unknown as ReturnType<typeof useLibraryStatus>)
    vi.mocked(useSyncedPlaylists).mockReturnValue({ data: [], isLoading: false, error: null } as unknown as ReturnType<typeof useSyncedPlaylists>)
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('renders "Your Library" page heading', () => {
    render(wrap(<Library />))
    expect(screen.getByRole('heading', { name: /your library/i })).toBeInTheDocument()
  })

  it('pins Liked Songs at the top', () => {
    render(wrap(<Library />))
    const pin = screen.getByRole('button', { name: 'Liked Songs' })
    const chip = screen.getByRole('button', { name: /^albums$/i })
    expect(pin.compareDocumentPosition(chip) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('renders Albums, Artists, Playlists filter chips', () => {
    render(wrap(<Library />))
    expect(screen.getByRole('button', { name: /^albums$/i })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^artists$/i })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^playlists$/i })).toBeInTheDocument()
  })

  it('defaults to Albums tab showing album cards', async () => {
    lib.rows.albums = [makeAlbum({ id: 'al1', name: 'OK Computer', artist: 'Radiohead' })]

    render(wrap(<Library />))
    expect(await screen.findByRole('button', { name: /ok computer/i })).toBeInTheDocument()
  })

  it('opens on Following when the address says so, and leaves it for another view', () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/library?view=following']}><Library /></MemoryRouter>
      </QueryClientProvider>,
    )
    expect(screen.getByTestId('following-skeleton')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Artists' }))
    expect(screen.queryByTestId('following-skeleton')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Following' }))
    expect(screen.getByTestId('following-skeleton')).toBeInTheDocument()
  })

  it('lists the views in the same order as the library rail', () => {
    render(wrap(<Library />))
    const group = screen.getByRole('group', { name: 'Library filter' })
    expect(Array.from(group.querySelectorAll('button')).map((b) => b.textContent)).toEqual([
      'Playlists', 'Albums', 'Artists', 'Songs', 'Following',
    ])
  })

  it('the filter box searches the whole library, and says so when nothing matches', async () => {
    lib.rows.albums = [
      makeAlbum({ id: 'a', name: 'OK Computer', artist: 'Radiohead' }),
      makeAlbum({ id: 'b', name: 'Blue', artist: 'Joni Mitchell' }),
    ]
    render(wrap(<Library />))
    const box = screen.getByRole('searchbox', { name: 'Filter albums' })
    await screen.findByRole('button', { name: 'OK Computer' })

    fireEvent.change(box, { target: { value: 'joni' } })
    await waitFor(() => expect(screen.queryByRole('button', { name: 'OK Computer' })).not.toBeInTheDocument())
    expect(screen.getByRole('button', { name: 'Blue' })).toBeInTheDocument()
    expect(lib.queries('albums').at(-1)).toContain('q=joni')

    fireEvent.change(box, { target: { value: 'zzz' } })
    expect(await screen.findByText('No matches')).toBeInTheDocument()
    // Not the "empty library" message: the library has music, the filter hides it.
    expect(screen.queryByText('Nothing here yet')).not.toBeInTheDocument()
  })

  it('the server sorts albums; the default is newest first', async () => {
    render(wrap(<Library />))
    const select = screen.getByRole('combobox', { name: 'Sort albums' })
    const asks = async (value: string, query: string) => {
      fireEvent.change(select, { target: { value } })
      await waitFor(() => expect(lib.queries('albums').at(-1)).toBe(query))
    }
    await waitFor(() => expect(lib.queries('albums')).toEqual(['sort=added&limit=60']))
    await asks('title', 'sort=title&limit=60')
    await asks('title-desc', 'sort=title&order=desc&limit=60')
    await asks('artist', 'sort=artist&limit=60')
    await asks('year-asc', 'sort=year&order=asc&limit=60')
  })

  it('keeps the view, order and words in the URL', async () => {
    lib.rows.artists = [makeArtist({ name: 'Joni Mitchell' })]
    render(wrap(<Library />, '/library?view=artists&sort=title-desc&q=joni'))
    expect(await screen.findByRole('button', { name: 'Joni Mitchell' })).toBeInTheDocument()
    expect(screen.getByRole('searchbox', { name: 'Filter artists' })).toHaveValue('joni')
    expect(screen.getByRole('combobox', { name: 'Sort artists' })).toHaveValue('title-desc')
    expect(lib.queries('artists')).toEqual(['sort=title&order=desc&q=joni&limit=60'])
  })

  it('has a Songs view; playing one queues the songs around it', async () => {
    const playTrackList = vi.fn()
    usePlayer.setState({ playTrackList })
    lib.rows.tracks = [makeTrack({ id: 'a', title: 'Alpha' }), makeTrack({ id: 'b', title: 'Beta' }), makeTrack({ id: 'c', title: 'Gamma' })]
    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: 'Songs' }))
    await screen.findByText('Beta')
    expect(screen.getByText('3 songs')).toBeInTheDocument()
    fireEvent.doubleClick(screen.getByText('Beta'))
    fireEvent.click(screen.getAllByRole('button', { name: /play/i }).find((b) => b.getAttribute('aria-label')?.includes('Beta'))!)
    expect(playTrackList.mock.calls[0][0].map((t: { id: string }) => t.id)).toEqual(['a', 'b', 'c'])
    expect(playTrackList.mock.calls[0][1]).toBe(1)
  })

  it('switches to Artists grid when Artists chip is clicked', async () => {
    lib.rows.artists = [makeArtist({ id: 'ar1', name: 'Radiohead' })]

    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^artists$/i }))
    expect(await screen.findByRole('button', { name: /radiohead/i })).toBeInTheDocument()
  })

  it('switches to Playlists grid when Playlists chip is clicked', async () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({
      data: [makeSyncedPlaylist({ id: 'sp1', name: 'My Playlist' })],
      isLoading: false,
      error: null,
    } as unknown as ReturnType<typeof useSyncedPlaylists>)

    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^playlists$/i }))
    expect(screen.getByRole('button', { name: /my playlist/i })).toBeInTheDocument()
  })

  it('shows EmptyState when album list is empty', async () => {
    render(wrap(<Library />))
    expect(await screen.findByText(/nothing here yet/i)).toBeInTheDocument()
  })

  it('shows EmptyState when artists list is empty', async () => {
    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^artists$/i }))
    expect(await screen.findByText(/nothing here yet/i)).toBeInTheDocument()
  })

  it('shows EmptyState when playlists list is empty', () => {
    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^playlists$/i }))
    expect(screen.getByText(/nothing here yet/i)).toBeInTheDocument()
  })

  it('shows a distinct error state (not the empty message) when albums fail to load', async () => {
    lib.other.albums = 500

    render(wrap(<Library />))
    expect(await screen.findByText(/couldn't load your library/i)).toBeInTheDocument()
    // Must NOT show the misleading "empty library" message during an outage
    expect(screen.queryByText(/nothing here yet/i)).not.toBeInTheDocument()

    lib.rows.albums = [makeAlbum({ name: 'Back again' })]
    delete lib.other.albums
    fireEvent.click(screen.getByRole('button', { name: /retry/i }))
    expect(await screen.findByRole('button', { name: 'Back again' })).toBeInTheDocument()
  })

  it('shows the error state when artists fail to load', async () => {
    lib.other.artists = 500

    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^artists$/i }))
    expect(await screen.findByText(/couldn't load your library/i)).toBeInTheDocument()
    expect(screen.queryByText(/nothing here yet/i)).not.toBeInTheDocument()
  })

  it('shows the error state when playlists fail to load', () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
      error: new Error('boom'),
      refetch: vi.fn(),
    } as unknown as ReturnType<typeof useSyncedPlaylists>)

    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^playlists$/i }))
    expect(screen.getByText(/couldn't load your library/i)).toBeInTheDocument()
    expect(screen.queryByText(/nothing here yet/i)).not.toBeInTheDocument()
  })

  it('shows skeleton grid while albums are loading', async () => {
    lib.fetch.mockReturnValue(new Promise(() => {}))

    render(wrap(<Library />))
    const skeletons = document.querySelectorAll('.rvb-shimmer')
    expect(skeletons.length).toBeGreaterThan(0)
  })

  it('shows skeleton grid while artists are loading', async () => {
    lib.fetch.mockReturnValue(new Promise(() => {}))

    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^artists$/i }))

    const skeletons = document.querySelectorAll('.rvb-shimmer')
    expect(skeletons.length).toBeGreaterThan(0)
  })

  it('shows skeleton grid while playlists are loading', () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({
      data: undefined,
      isLoading: true,
      error: null,
    } as unknown as ReturnType<typeof useSyncedPlaylists>)

    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^playlists$/i }))

    const skeletons = document.querySelectorAll('.rvb-shimmer')
    expect(skeletons.length).toBeGreaterThan(0)
  })

  it('navigates to /album/library/:id when an album card is clicked', async () => {
    lib.rows.albums = [makeAlbum({ id: 'al42', name: 'Kid A', artist: 'Radiohead' })]

    render(wrapWithRoutes(<Library />))

    const card = await screen.findByRole('button', { name: /kid a/i })
    expect(card).toBeInTheDocument()
    fireEvent.click(card)
    expect(screen.getByTestId('album-page')).toBeInTheDocument()
  })

  it('navigates to /artist/library/:id when an artist card is clicked', async () => {
    lib.rows.artists = [makeArtist({ id: 'ar42', name: 'Radiohead' })]

    render(wrapWithRoutes(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^artists$/i }))
    fireEvent.click(await screen.findByRole('button', { name: /radiohead/i }))
    expect(screen.getByTestId('artist-page')).toBeInTheDocument()
  })

  it('navigates to /playlist/:id when a managed playlist card is clicked', () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({
      data: [makeSyncedPlaylist({ id: 'sp99', name: 'My Vibes' })],
      isLoading: false,
      error: null,
    } as unknown as ReturnType<typeof useSyncedPlaylists>)

    render(wrapWithRoutes(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^playlists$/i }))

    const card = screen.getByRole('button', { name: /my vibes/i })
    expect(card).toBeInTheDocument()
    fireEvent.click(card)
    expect(screen.getByTestId('synced-playlist-page')).toBeInTheDocument()
  })

  it('shows "Import from Spotify" button on the default Albums filter (always visible)', () => {
    render(wrap(<Library />))
    // Default filter is albums — button must already be present without switching tabs
    const importBtn = screen.getByRole('button', { name: /import from spotify/i })
    expect(importBtn).toBeInTheDocument()
  })

  it('"Import from Spotify" button opens the dialog regardless of active filter', () => {
    render(wrap(<Library />))
    const importBtn = screen.getByRole('button', { name: /import from spotify/i })

    // Dialog is closed initially
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()

    // Clicking opens it
    fireEvent.click(importBtn)
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: /import from spotify/i })).toBeInTheDocument()
  })

  it('groups playlists shared with the user, and finds them by owner', () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({
      data: [
        makeSyncedPlaylist({ id: 'sp1', name: 'Mine', role: 'owner', ownerName: 'me' }),
        makeSyncedPlaylist({ id: 'sp2', name: 'Theirs', role: 'viewer', ownerName: 'bea' }),
      ],
      isLoading: false,
      error: null,
    } as unknown as ReturnType<typeof useSyncedPlaylists>)
    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: 'Playlists' }))
    const shared = screen.getByRole('region', { name: 'Shared with you' })
    expect(shared).toHaveTextContent('Theirs')
    expect(shared).toHaveTextContent('By bea · 12 tracks')
    expect(shared).not.toHaveTextContent('Mine')
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'bea' } })
    expect(screen.queryByText('Mine')).toBeNull()
    expect(screen.getByText('Theirs')).toBeInTheDocument()
  })

  it('renders managed playlists in the Playlists grid', () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({
      data: [makeSyncedPlaylist({ id: 'sp1', name: 'Synced One' })],
      isLoading: false,
      error: null,
    } as unknown as ReturnType<typeof useSyncedPlaylists>)

    render(wrap(<Library />))
    fireEvent.click(screen.getByRole('button', { name: /^playlists$/i }))

    expect(screen.getByRole('button', { name: /synced one/i })).toBeInTheDocument()
  })
})

// ------------------------------------------------------------------
// Library starting indicator
// ------------------------------------------------------------------

describe('Library starting indicator', () => {
  beforeEach(async () => {
    const { useLibraryStatus } = await import('../lib/libraryApi')
    lib = fakeLibrary()
    vi.mocked(useLibraryStatus).mockReturnValue({ data: { mode: 'built-in', state: 'ready' }, isLoading: false, error: null } as unknown as ReturnType<typeof useLibraryStatus>)
    vi.mocked(useSyncedPlaylists).mockReturnValue({ data: [], isLoading: false, error: null } as unknown as ReturnType<typeof useSyncedPlaylists>)
  })

  afterEach(() => vi.clearAllMocks())

  it('shows a starting banner when the bundled library is starting', async () => {
    const { useLibraryStatus } = await import('../lib/libraryApi')
    vi.mocked(useLibraryStatus).mockReturnValue({
      data: { mode: 'built-in', state: 'starting' },
      isLoading: false,
      error: null,
    } as unknown as ReturnType<typeof useLibraryStatus>)

    render(wrap(<Library />))
    expect(screen.getByText(/library starting/i)).toBeInTheDocument()
  })

  it('shows a degraded banner when the library is degraded', async () => {
    const { useLibraryStatus } = await import('../lib/libraryApi')
    vi.mocked(useLibraryStatus).mockReturnValue({
      data: { mode: 'built-in', state: 'degraded' },
      isLoading: false,
      error: null,
    } as unknown as ReturnType<typeof useLibraryStatus>)

    render(wrap(<Library />))
    expect(screen.getByText(/library unavailable/i)).toBeInTheDocument()
  })

  it('shows no status banner when library is ready', () => {
    render(wrap(<Library />))
    expect(screen.queryByText(/library starting/i)).not.toBeInTheDocument()
    expect(screen.queryByText(/library unavailable/i)).not.toBeInTheDocument()
  })
})

import { describe, it, expect, beforeEach, vi } from 'vitest'
import { render, screen, waitFor, fireEvent, act } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import Stats from './Stats'
import type { SummaryStats, TopRow, RecentRow } from '../lib/statsApi'

// ── statsApi mock ─────────────────────────────────────────────────────────────
const mockSummary = vi.fn()
const mockTopTracks = vi.fn()
const mockTopArtists = vi.fn()
const mockTopAlbums = vi.fn()
const mockRecent = vi.fn()

vi.mock('../lib/statsApi', () => ({
  summary: (...args: unknown[]) => mockSummary(...args),
  topTracks: (...args: unknown[]) => mockTopTracks(...args),
  topArtists: (...args: unknown[]) => mockTopArtists(...args),
  topAlbums: (...args: unknown[]) => mockTopAlbums(...args),
  recent: (...args: unknown[]) => mockRecent(...args),
  timeline: vi.fn().mockResolvedValue([]),
  clock: vi.fn().mockResolvedValue([]),
}))

// ── libraryApi mock ───────────────────────────────────────────────────────────
vi.mock('../lib/libraryApi', () => ({
  coverUrl: (id: string, size = 300) => (id ? `/api/v1/cover/${id}?size=${size}` : ''),
  trackCoverUrl: vi.fn(),
}))

// ── react-router mocks ────────────────────────────────────────────────────────
const mockNavigate = vi.fn()
vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>()
  return { ...actual, useNavigate: () => mockNavigate }
})

// ── playerStore mock ──────────────────────────────────────────────────────────
const mockPlayTrackList = vi.fn()
vi.mock('../lib/playerStore', () => ({
  usePlayer: (sel: (s: { playTrackList: typeof mockPlayTrackList }) => unknown) =>
    sel({ playTrackList: mockPlayTrackList }),
}))

// ── Fixtures ──────────────────────────────────────────────────────────────────
const SUMMARY: SummaryStats = {
  Plays: 42,
  DistinctTracks: 15,
  DistinctArtists: 5,
  DistinctAlbums: 3,
  MsPlayed: 9_000_000, // 2h 30m
}

const TOP_TRACKS: TopRow[] = [
  { CatalogID: 'cat-1', Title: 'Neon Night', Artist: 'Synthwave Inc', Album: 'Retrowave', Plays: 12, MsPlayed: 2_400_000, libraryAlbumId: 'album-retrowave', libraryCoverId: 'cover-retrowave' },
  { CatalogID: 'cat-2', Title: 'Digital Rain', Artist: 'Cyber Trio', Album: 'Matrix OST', Plays: 8, MsPlayed: 1_600_000 },
]

// Real API shape: TopArtists → Artist field is the name, Title is empty.
const TOP_ARTISTS: TopRow[] = [
  { CatalogID: 'cat-artist', Title: '', Artist: 'Radiohead', Album: '', Source: 'spotify', ArtistExternalID: 'sp-radiohead', CoverURL: 'https://img/radiohead.jpg', Plays: 20, MsPlayed: 4_000_000 },
]

// Real API shape: TopAlbums → Album field is the name, Artist is also populated, Title is empty.
const TOP_ALBUMS: TopRow[] = [
  { CatalogID: 'cat-album', Title: '', Artist: 'Radiohead', Album: 'OK Computer', Source: 'spotify', AlbumExternalID: 'sp-okc', CoverURL: 'https://img/okc.jpg', Plays: 15, MsPlayed: 3_000_000 },
]

const RECENT: RecentRow[] = [
  { ID: 'p1', CatalogID: 'cat-1', Title: 'Neon Night', Artist: 'Synthwave Inc', Album: 'Retrowave', PlayedAt: Math.floor(Date.now() / 1000) - 120 },
  { ID: 'p2', CatalogID: 'cat-2', Title: 'Digital Rain', Artist: 'Cyber Trio', Album: 'Matrix OST', PlayedAt: Math.floor(Date.now() / 1000) - 3700 },
]

// ── Test helpers ──────────────────────────────────────────────────────────────
function makeClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } },
  })
}

function renderStats() {
  const client = makeClient()
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <Stats />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('Stats page', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockSummary.mockResolvedValue(SUMMARY)
    mockTopTracks.mockResolvedValue(TOP_TRACKS)
    mockTopArtists.mockResolvedValue(TOP_ARTISTS)
    mockTopAlbums.mockResolvedValue(TOP_ALBUMS)
    mockRecent.mockResolvedValue(RECENT)
    mockPlayTrackList.mockReturnValue(undefined)
  })

  // ── Summary cards ─────────────────────────────────────────────────────────

  it('renders the page heading', async () => {
    renderStats()
    await waitFor(() => expect(screen.getByRole('heading', { name: /stats/i })).toBeInTheDocument())
  })

  it('renders summary card: songs played count', async () => {
    renderStats()
    await waitFor(() => expect(screen.getByText('42')).toBeInTheDocument())
  })

  it('renders summary card: time listened formatted as hours + minutes', async () => {
    renderStats()
    // 9_000_000 ms = 150 min = 2h 30m
    await waitFor(() => expect(screen.getByText('2h 30m')).toBeInTheDocument())
  })

  it('renders summary card: distinct tracks count', async () => {
    renderStats()
    await waitFor(() => expect(screen.getByText('15')).toBeInTheDocument())
  })

  it('renders summary card: distinct artists count', async () => {
    renderStats()
    await waitFor(() => expect(screen.getByText('5')).toBeInTheDocument())
  })

  it('renders summary card: distinct albums count', async () => {
    renderStats()
    await waitFor(() => expect(screen.getByText('3')).toBeInTheDocument())
  })

  // ── Error state ───────────────────────────────────────────────────────────

  it('renders an error message (not a blank page) when the summary query fails', async () => {
    mockSummary.mockRejectedValue(new Error('boom'))
    renderStats()
    // Heading still renders, plus a clear error message + retry
    expect(await screen.findByText(/couldn't load your stats/i)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /retry/i })).toBeInTheDocument()
    // Must not fall through to the misleading "no listening history" empty state
    expect(screen.queryByText(/no listening history yet/i)).not.toBeInTheDocument()
  })

  // ── Top tracks list ───────────────────────────────────────────────────────

  it('renders top track title', async () => {
    renderStats()
    await waitFor(() => {
      const els = screen.getAllByText('Neon Night')
      expect(els.length).toBeGreaterThan(0)
    })
  })

  it('renders rank number for top track', async () => {
    renderStats()
    await waitFor(() => {
      const els = screen.getAllByText('1')
      expect(els.length).toBeGreaterThan(0)
    })
  })

  it('renders top track cover img using the library cover the server found', async () => {
    renderStats()
    await waitFor(() => {
      const imgs = screen.getAllByRole('img')
      const cover = imgs.find((img) => img.getAttribute('src')?.includes('cover-retrowave'))
      expect(cover).toBeTruthy()
    })
  })

  it('renders artist, album, and catalog-cover fallbacks in stats lists', async () => {
    renderStats()
    await waitFor(() => {
      const sources = screen.getAllByRole('img').map((img) => img.getAttribute('src'))
    expect(sources).toContain('https://img/radiohead.jpg')
    expect(sources).toContain('https://img/okc.jpg')
      // The server found no library cover for Matrix OST: recent/top
      // rows must still resolve the canonical catalog cover.
      expect(sources).toContain('/api/v1/cover/cat-2?size=48')
    })
  })

  it('links artists and albums to the library, or nowhere when they are not in it', async () => {
    mockTopArtists.mockResolvedValue([{ CatalogID: 'c', Title: '', Artist: 'Joni Mitchell', Album: '', Plays: 1, MsPlayed: 1, libraryArtistId: 'ar/1' }])
    mockTopAlbums.mockResolvedValue([
      { CatalogID: 'c', Title: '', Artist: 'Joni Mitchell', Album: 'Blue', Plays: 1, MsPlayed: 1, libraryAlbumId: 'al1' },
      { CatalogID: 'd', Title: '', Artist: 'Gone', Album: 'Lost Album', Plays: 1, MsPlayed: 1 },
    ])
    renderStats()
    fireEvent.click(await screen.findByRole('button', { name: 'Joni Mitchell' }))
    expect(mockNavigate).toHaveBeenLastCalledWith('/artist/library/ar%2F1')
    fireEvent.click(await screen.findByRole('button', { name: 'Blue' }))
    expect(mockNavigate).toHaveBeenLastCalledWith('/album/library/al1')
    mockNavigate.mockClear()
    fireEvent.click(await screen.findByText('Lost Album'))
    expect(mockNavigate).not.toHaveBeenCalled()
  })

  it('renders top track play count and time', async () => {
    renderStats()
    // Track 1: 12 plays, 2400000 ms = 40m
    await waitFor(() => expect(screen.getByText(/12 plays/i)).toBeInTheDocument())
  })

  // ── Top artists list ──────────────────────────────────────────────────────

  // B2 contract guard: TopArtists rows have Artist as the display name, Title is empty.
  // This test RED'd before the B2 fix (TopList was rendering row.Title which is '' for artists,
  // so the artist name would never appear in the primary name slot).
  it('renders top artist name in the primary slot (Artist field, not blank Title)', async () => {
    renderStats()
    await waitFor(() => {
      // TOP_ARTISTS fixture: { Artist: 'Radiohead', Title: '' }
      // After B2 fix, the primary label div (font-semibold text-primary) must contain 'Radiohead'.
      // Use getAllByText because 'Radiohead' may appear in multiple slots.
      const els = screen.getAllByText('Radiohead')
      expect(els.length).toBeGreaterThan(0)
      // At least one must be in the bold primary-name slot
      const primaryEls = els.filter((el) =>
        el.className.includes('font-semibold') && el.className.includes('text-primary')
      )
      expect(primaryEls.length).toBeGreaterThan(0)
    })
  })

  // ── Top albums list ───────────────────────────────────────────────────────

  // B2 contract guard: TopAlbums rows have Album as the display name, Title is empty.
  // This test RED'd before the B2 fix (TopList was rendering row.Title which is '' for albums).
  it('renders top album name from Album field (not Title)', async () => {
    renderStats()
    // TOP_ALBUMS fixture: { Album: 'OK Computer', Title: '' }
    // After B2 fix, the primary label comes from row.Album for kind==='album'
    await waitFor(() => expect(screen.getByText('OK Computer')).toBeInTheDocument())
  })

  // B3 contract guard: clicking a top-TRACK row must call playTrackList, NOT navigate
  // to an album route using a canonical track id (trk_…) — that dead-links (404).
  // This test RED'd before the B3 fix (entityPath returned '/album/library/cat-1').
  it('clicking a top-track row calls playTrackList (not navigate)', async () => {
    renderStats()
    // Wait for the top-tracks list to appear
    await waitFor(() => expect(screen.getAllByText('Neon Night').length).toBeGreaterThan(0))

    // TOP_TRACKS[0]: { CatalogID: 'cat-1', Title: 'Neon Night', Artist: 'Synthwave Inc', Album: 'Retrowave' }
    const trackBtn = screen.getByRole('button', { name: /neon night by synthwave inc/i })
    fireEvent.click(trackBtn)

    // playTrackList must have been called; navigate must NOT have been called with a trk_ album path
    await waitFor(() => {
      expect(mockPlayTrackList).toHaveBeenCalledTimes(1)
      const [tracks, idx] = mockPlayTrackList.mock.calls[0]
      expect(idx).toBe(0)
      expect(tracks[0].id).toBe('cat-1')
      expect(tracks[0].title).toBe('Neon Night')
      expect(tracks[0].artist).toBe('Synthwave Inc')
    })
    // Navigate must NOT have been called with the dead album/trk_ path
    expect(mockNavigate).not.toHaveBeenCalledWith(expect.stringContaining('/album/library/cat-1'))
  })

  it('opens external artist and album pages from source identities', async () => {
    renderStats()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Radiohead' })).toBeInTheDocument())

    fireEvent.click(screen.getByRole('button', { name: 'Radiohead' }))
    expect(mockNavigate).toHaveBeenCalledWith('/artist/spotify/sp-radiohead')

    fireEvent.click(screen.getByRole('button', { name: 'OK Computer' }))
    expect(mockNavigate).toHaveBeenCalledWith('/album/spotify/sp-okc')
  })

  // ── Recently played ───────────────────────────────────────────────────────

  it('renders recently-played section with track title', async () => {
    renderStats()
    await waitFor(() => {
      // Digital Rain appears in both top-tracks list AND recently-played
      const els = screen.getAllByText('Digital Rain')
      expect(els.length).toBeGreaterThan(0)
    })
  })

  it('renders relative time for recently-played row', async () => {
    renderStats()
    // PlayedAt = now - 120s => ~"2m ago"
    await waitFor(() => expect(screen.getByText(/2m ago/i)).toBeInTheDocument())
  })

  // ── Range selector re-fetch ───────────────────────────────────────────────

  it('refetches when range changes: summary is called with new range params', async () => {
    renderStats()
    await waitFor(() => expect(mockSummary).toHaveBeenCalledTimes(1))

    const callsBefore = mockSummary.mock.calls.length
    const fromBefore = mockSummary.mock.calls[0][0].from

    // Click "7d" chip — changes range from 30d default
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: '7 days' }))
    })

    await waitFor(() => {
      expect(mockSummary.mock.calls.length).toBeGreaterThan(callsBefore)
      // The new call has a different (more recent) "from" timestamp
      const lastFrom = mockSummary.mock.calls[mockSummary.mock.calls.length - 1][0].from
      expect(lastFrom).toBeGreaterThan(fromBefore)
    })
  })

  it('refetches topTracks when range changes to "7d"', async () => {
    renderStats()
    await waitFor(() => expect(mockTopTracks).toHaveBeenCalledTimes(1))

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: '7 days' }))
    })

    await waitFor(() => {
      expect(mockTopTracks.mock.calls.length).toBeGreaterThan(1)
    })
  })

  // ── Empty state ───────────────────────────────────────────────────────────

  it('shows empty state when summary has no plays', async () => {
    mockSummary.mockResolvedValue({ ...SUMMARY, Plays: 0 })
    mockTopTracks.mockResolvedValue([])
    mockTopArtists.mockResolvedValue([])
    mockTopAlbums.mockResolvedValue([])
    mockRecent.mockResolvedValue([])
    renderStats()
    await waitFor(() =>
      expect(screen.getByText(/no listening history/i)).toBeInTheDocument()
    )
  })

  // ── Live range ────────────────────────────────────────────────────────────
  // A play recorded while the page is open refreshes the stats. That refetch
  // must look up to the current time, not to when the page was opened.
  it('refetches up to the current time after a play is recorded', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['Date'] })
    try {
      const client = makeClient()
      render(
        <QueryClientProvider client={client}>
          <MemoryRouter>
            <Stats />
          </MemoryRouter>
        </QueryClientProvider>,
      )
      await waitFor(() => expect(mockSummary).toHaveBeenCalledTimes(1))
      const firstTo = mockSummary.mock.calls[0][0].to

      vi.setSystemTime(Date.now() + 10 * 60_000)
      await act(async () => {
        await client.invalidateQueries({ queryKey: ['stats'] })
      })

      await waitFor(() => expect(mockSummary.mock.calls.length).toBeGreaterThan(1))
      const lastTo = mockSummary.mock.calls[mockSummary.mock.calls.length - 1][0].to
      expect(lastTo).toBeGreaterThanOrEqual(firstTo + 600)
    } finally {
      vi.useRealTimers()
    }
  })
})

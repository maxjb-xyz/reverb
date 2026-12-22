import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { MemoryRouter, Routes, Route } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { LibraryRail } from './LibraryRail'
import { usePlayer } from '../../lib/playerStore'
import type { Track } from '../../lib/types'
import { fakeLibrary } from '../../test/fakeLibrary'

// Mock library API hooks
vi.mock('../../lib/libraryApi', () => ({
  coverUrl: vi.fn((id: string) => `/covers/${id}`),
  createPlaylist: vi.fn(),
}))

// Mock synced playlist API — also mock importPlaylist used by ImportPlaylistDialog
vi.mock('../../lib/syncedPlaylistApi', () => ({
  useSyncedPlaylists: vi.fn(),
  importPlaylist: vi.fn(),
}))

import { createPlaylist } from '../../lib/libraryApi'
import { useSyncedPlaylists } from '../../lib/syncedPlaylistApi'

const SYNCED_PLAYLISTS = [
  { id: 'sp1', name: 'Chill Mix', coverUrl: 'http://img/sp1.jpg', source: 'spotify', externalId: 'ext1', syncEnabled: true, syncIntervalSec: 3600, autoDownload: false, lastSyncedAt: 0, trackCount: 10 },
  { id: 'sp2', name: 'Road Trip', coverUrl: 'http://img/sp2.jpg', source: 'library', externalId: 'ext2', syncEnabled: false, syncIntervalSec: 0, autoDownload: false, lastSyncedAt: 0, trackCount: 5 },
]
const ALBUMS = [
  { id: 'al1', name: 'Dark Side', artistId: 'ar1', artist: 'Pink Floyd', coverArtId: 'c3', year: 1973, songCount: 10, durationMs: 2400000 },
]
const ARTISTS = [
  { id: 'ar1', name: 'Pink Floyd', coverArtId: 'c4', albumCount: 3 },
]

function track(id: string): Track {
  return {
    id, title: 'Song', albumId: 'al1', album: 'Dark Side',
    artistId: 'ar1', artist: 'Pink Floyd', coverArtId: 'c3',
    trackNumber: 1, discNumber: 1, durationMs: 200000, bitRate: 320,
    suffix: 'mp3', contentType: 'audio/mpeg',
  }
}

function renderRail(initialPath = '/') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialPath]}>
        <Routes>
          <Route path="*" element={<LibraryRail />} />
          <Route path="/liked" element={<div data-testid="liked-page" />} />
          <Route path="/library" element={<div data-testid="library-page" />} />
          <Route path="/album/:source/:id" element={<div data-testid="album-page" />} />
          <Route path="/artist/:source/:id" element={<div data-testid="artist-page" />} />
          <Route path="/playlist/:id" element={<div data-testid="synced-playlist-page" />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

let lib: ReturnType<typeof fakeLibrary>
afterEach(() => vi.unstubAllGlobals())

describe('LibraryRail', () => {
  beforeEach(() => {
    lib = fakeLibrary({ albums: ALBUMS, artists: ARTISTS })
    vi.mocked(useSyncedPlaylists).mockReturnValue({ data: SYNCED_PLAYLISTS, isLoading: false } as unknown as ReturnType<typeof useSyncedPlaylists>)
    vi.mocked(createPlaylist).mockResolvedValue({
      id: 'new-pl',
      name: 'New Playlist',
      coverUrl: '',
      source: 'library',
      externalId: 'new-pl',
      syncEnabled: false,
      syncIntervalSec: 0,
      autoDownload: false,
      lastSyncedAt: 0,
      trackCount: 0,
      ownedCount: 0,
      totalCount: 0,
      tracks: [],
    })
    // Reset player
    usePlayer.setState({ current: null, queue: [], index: -1, playing: false, currentTimeMs: 0, durationMs: 0, bufferedMs: 0, volume: 1, shuffle: false, repeat: 'off' })
  })

  it('renders the Your Library heading', () => {
    renderRail()
    expect(screen.getByText('Your Library')).toBeInTheDocument()
  })

  it('pins Liked Songs above every list', () => {
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: 'Albums' }))
    fireEvent.click(screen.getByRole('button', { name: 'Liked Songs' }))
    expect(screen.getByTestId('liked-page')).toBeInTheDocument()
  })

  it('shows Playlists chip selected by default and renders managed playlist names', () => {
    renderRail()
    expect(screen.getByText('Chill Mix')).toBeInTheDocument()
    expect(screen.getByText('Road Trip')).toBeInTheDocument()
  })

  it('switching to Albums chip shows albums', async () => {
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: /albums/i }))
    expect(await screen.findByText('Dark Side')).toBeInTheDocument()
    // playlists no longer visible
    expect(screen.queryByText('Chill Mix')).not.toBeInTheDocument()
  })

  it('switching to Artists chip shows artists', async () => {
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: /artists/i }))
    expect(await screen.findByText('Pink Floyd')).toBeInTheDocument()
    expect(screen.queryByText('Chill Mix')).not.toBeInTheDocument()
  })

  it('pages through every album, not only the newest', async () => {
    lib.rows.albums = Array.from({ length: 130 }, (_, i) => ({ ...ALBUMS[0], id: `al${i}`, name: `Album ${i}` }))
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: 'Albums' }))
    await screen.findByText('Album 59')
    fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 119')
    fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await screen.findByText('Album 129')
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument()
  })

  it('says so when there are no albums', async () => {
    lib.rows.albums = []
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: 'Albums' }))
    expect(await screen.findByText('No albums yet')).toBeInTheDocument()
  })

  it('shows skeleton rows while loading', () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({ data: undefined, isLoading: true } as unknown as ReturnType<typeof useSyncedPlaylists>)
    renderRail()
    expect(screen.getAllByTestId('lib-skeleton').length).toBeGreaterThan(0)
  })

  it('shows EmptyState when synced playlists list is empty', () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({ data: [], isLoading: false } as unknown as ReturnType<typeof useSyncedPlaylists>)
    renderRail()
    expect(screen.getByText(/no playlists/i)).toBeInTheDocument()
  })

  it('highlights the currently-playing album row with text-accent and Equalizer', async () => {
    // Playing a track whose albumId matches al1
    usePlayer.setState({ current: track('t1'), queue: [track('t1')], index: 0, playing: true, currentTimeMs: 0, durationMs: 200000, bufferedMs: 0, volume: 1, shuffle: false, repeat: 'off' })
    renderRail()
    // Switch to albums
    fireEvent.click(screen.getByRole('button', { name: /albums/i }))
    // The equalizer should be visible (eq-bar testids)
    expect((await screen.findAllByTestId('eq-bar')).length).toBeGreaterThan(0)
  })

  it('clicking the "Your Library" header navigates to /library', () => {
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: /open your library/i }))
    expect(screen.getByTestId('library-page')).toBeInTheDocument()
  })

  it('clicking an album row navigates to /album/:id', async () => {
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: /albums/i }))
    const albumBtn = await screen.findByRole('button', { name: 'Dark Side' })
    expect(albumBtn).toBeInTheDocument()
    fireEvent.click(albumBtn)
    expect(screen.getByTestId('album-page')).toBeInTheDocument()
  })

  it('clicking an artist row navigates to /artist/:id', async () => {
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: /artists/i }))
    const artistBtn = await screen.findByRole('button', { name: 'Pink Floyd' })
    expect(artistBtn).toBeInTheDocument()
    fireEvent.click(artistBtn)
    expect(screen.getByTestId('artist-page')).toBeInTheDocument()
  })

  it('clicking a managed playlist row navigates to /playlist/:id', () => {
    renderRail()
    // Playlists are shown by default
    const playlistBtn = screen.getByRole('button', { name: 'Chill Mix' })
    expect(playlistBtn).toBeInTheDocument()
    fireEvent.click(playlistBtn)
    expect(screen.getByTestId('synced-playlist-page')).toBeInTheDocument()
  })

  it('renders an "Import from Spotify" icon button in the rail header', () => {
    renderRail()
    expect(screen.getByRole('button', { name: /import from spotify/i })).toBeInTheDocument()
  })

  it('clicking the "Import from Spotify" rail button opens the import dialog', () => {
    renderRail()
    // Dialog should not be open initially
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /import from spotify/i }))

    // Dialog should now be open
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: /import from spotify/i })).toBeInTheDocument()
    // URL input inside the dialog is visible
    expect(screen.getByLabelText(/playlist url/i)).toBeInTheDocument()
  })

  it('creating a playlist navigates to /playlist/:id', async () => {
    renderRail()
    fireEvent.click(screen.getByRole('button', { name: /create playlist/i }))
    await waitFor(() => {
      expect(screen.getByTestId('synced-playlist-page')).toBeInTheDocument()
    })
  })

  it('groups playlists shared with the user, with their owner', () => {
    vi.mocked(useSyncedPlaylists).mockReturnValue({
      data: [
        { ...SYNCED_PLAYLISTS[0], role: 'viewer', ownerName: 'bea' },
        { ...SYNCED_PLAYLISTS[1], role: 'owner', ownerName: 'me' },
      ],
      isLoading: false,
    } as unknown as ReturnType<typeof useSyncedPlaylists>)
    renderRail()
    const shared = screen.getByRole('region', { name: 'Shared with you' })
    expect(shared).toHaveTextContent('Chill MixBy bea · 10 tracks')
    expect(shared).not.toHaveTextContent('Road Trip')
    expect(screen.getByRole('button', { name: 'Road Trip' })).toHaveTextContent('Playlist · 5 tracks')
  })
})

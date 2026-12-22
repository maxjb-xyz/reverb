import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, fireEvent, waitFor } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import Search from './Search'
import { fakeLibrary } from '../test/fakeLibrary'
import { engine } from '../lib/playerStore'
import { useSearch } from '../lib/searchStore'
import { makeTrack, makeAlbum } from '../test/factories'

beforeEach(() => useSearch.setState({ query: '' }))


const postDownloadMock = vi.fn((_req: unknown) => Promise.resolve({ id: 'j-album', status: 'queued' } as never))
vi.mock('../lib/downloadApi', () => ({
  postDownload: (req: unknown) => postDownloadMock(req),
  reqFromResult: (r: { source: string; externalId: string }) => ({ source: r.source, externalId: r.externalId }),
}))
// Download jobs the store holds; tests seed this to simulate finished downloads.
const mockDownloadJobs: Record<string, unknown> = {}
vi.mock('../lib/downloadStore', () => {
  const state = () => ({ jobs: mockDownloadJobs, byExternal: () => undefined })
  return {
    useDownloads: Object.assign(
      vi.fn((sel?: (s: ReturnType<typeof state>) => unknown) => (sel ? sel(state()) : state())),
      { getState: () => ({ upsert: vi.fn() }) },
    ),
  }
})
afterEach(() => {
  for (const k of Object.keys(mockDownloadJobs)) delete mockDownloadJobs[k]
})
vi.mock('../lib/adaptersApi', () => ({
  useAdapters: vi.fn(() => ({ data: [] })),
}))

const stubTrack = makeTrack({ id: 't1', title: 'Found Song', artist: 'A', durationMs: 1000, trackNumber: 1 })
const stubAlbum = makeAlbum({ id: 'al1', name: 'Found Album', artist: 'A' })

function wrap(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return (
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>
  )
}

describe('Search (empty query)', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('shows the library as tiles when no query is typed', async () => {
    const lib = fakeLibrary()
    lib.other = {
      genres: { genres: Array.from({ length: 23 }, (_, i) => ({ key: `g/${i}`, label: `Genre ${i}`, tracks: 9, albums: 1, coverArtId: 'c' })) },
      decades: { decades: [{ decade: 1990, tracks: 4, albums: 2, coverArtId: '' }] },
      moods: { moods: [{ key: 'calm', label: 'Calm', description: 'Soft', tracks: 12, coverArtId: '' }] },
    }
    render(wrap(<Search />))
    expect(screen.getByTestId('browse-skeleton')).toBeInTheDocument()
    expect(await screen.findByRole('link', { name: '1990s' })).toHaveAttribute('href', '/browse/decade/1990')
    expect(await screen.findByRole('link', { name: 'Calm' })).toHaveAttribute('href', '/browse/mood/calm')
    expect(await screen.findByRole('link', { name: 'Genre 3' })).toHaveAttribute('href', '/browse/genre/g%2F3')
    expect(screen.queryByRole('link', { name: 'Genre 22' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show all 23 genres' }))
    expect(screen.getByRole('link', { name: 'Genre 22' })).toBeInTheDocument()
  })

  it('leaves out moods when there are none', async () => {
    const lib = fakeLibrary()
    lib.other = { genres: { genres: [] }, decades: { decades: [{ decade: 1990, tracks: 4, albums: 2, coverArtId: '' }] }, moods: { moods: [] } }
    render(wrap(<Search />))
    await screen.findByRole('link', { name: '1990s' })
    expect(screen.queryByText('Moods')).not.toBeInTheDocument()
    expect(screen.queryByText('Genres')).not.toBeInTheDocument()
  })

  it('shows an EmptyState prompt while the library is not indexed', async () => {
    fakeLibrary().other = { genres: 503, decades: 503, moods: 503 }

    render(wrap(<Search />))
    // "Find your music" is the EmptyState title
    expect(await screen.findByText(/find your music/i)).toBeInTheDocument()
  })
})

describe('Search (URL sync)', () => {
  beforeEach(() => {
    // A non-empty query opens the Everywhere stream; jsdom has no EventSource.
    class StubES {
      onmessage: ((ev: MessageEvent) => void) | null = null
      onerror: ((ev: Event) => void) | null = null
      addEventListener() {}
      close() {}
    }
    vi.stubGlobal('EventSource', StubES as unknown as typeof EventSource)
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ tracks: [], albums: [], artists: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } })))
  })
  afterEach(() => vi.unstubAllGlobals())

  function LocationProbe() {
    const loc = useLocation()
    return <span data-testid="loc">{loc.pathname + loc.search}</span>
  }
  function wrapAt(entry: string) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    return (
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[entry]}>
          <Search />
          <LocationProbe />
        </MemoryRouter>
      </QueryClientProvider>
    )
  }

  it('seeds the query from ?q= so a search link opens its results', async () => {
    render(wrapAt('/search?q=radiohead'))
    await waitFor(() => expect(useSearch.getState().query).toBe('radiohead'))
    expect(screen.queryByText(/find your music/i)).not.toBeInTheDocument()
    expect(screen.getByTestId('loc')).toHaveTextContent('/search?q=radiohead')
  })

  it('writes the typed query to the URL and clears it when emptied', async () => {
    render(wrapAt('/search'))
    const input = screen.getByPlaceholderText(/search your library/i)
    fireEvent.change(input, { target: { value: 'kid a' } })
    await waitFor(() => expect(screen.getByTestId('loc')).toHaveTextContent('/search?q=kid+a'))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: '' } })
    await waitFor(() => expect(screen.getByTestId('loc').textContent).toBe('/search'))
  })

  it('a query already in the shared store (typed in the top bar) lands in the URL', async () => {
    useSearch.setState({ query: 'in rainbows' })
    render(wrapAt('/search'))
    await waitFor(() => expect(screen.getByTestId('loc')).toHaveTextContent('/search?q=in+rainbows'))
  })
})

describe('Search (blended results)', () => {
  beforeEach(() => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        new Response(
          JSON.stringify({
            tracks: [stubTrack],
            albums: [stubAlbum],
            artists: [{ id: 'ar1', name: 'Found Artist', coverArtId: '', albumCount: 1 }],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      ),
    )
  })
  afterEach(() => vi.unstubAllGlobals())

  it('renders results in sections after typing a query', async () => {
    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'found' } })
    await waitFor(() => expect(screen.getByText('Found Song')).toBeInTheDocument())
    expect(screen.getByText('Found Album')).toBeInTheDocument()
    expect(screen.getByText('Found Artist')).toBeInTheDocument()
  })

  it('uses the blended-search placeholder', () => {
    render(wrap(<Search />))
    expect(screen.getByPlaceholderText('Search your library — or everywhere')).toBeInTheDocument()
  })

  it('waits for external search to finish before showing the empty state', async () => {
    let stream: { onerror: (() => void) | null } | null = null
    class StubEventSource {
      onmessage: ((event: MessageEvent) => void) | null = null
      onerror: (() => void) | null = null
      constructor() { stream = this }
      close() {}
    }
    vi.stubGlobal('EventSource', StubEventSource as unknown as typeof EventSource)
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ tracks: [], albums: [], artists: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } })))
    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'missing' } })
    await new Promise((resolve) => setTimeout(resolve, 450))
    await waitFor(() => expect(stream).not.toBeNull())
    expect(screen.queryByText('No results')).toBeNull()
    act(() => stream!.onerror?.())
    await waitFor(() => expect(screen.getByText('No results')).toBeInTheDocument())
    vi.unstubAllGlobals()
  })

  it('calls engine.playTrackList with track list and index when a track row is double-clicked', async () => {
    const spy = vi.spyOn(engine, 'playTrackList').mockImplementation(() => {})
    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'found' } })
    await waitFor(() => expect(screen.getByText('Found Song')).toBeInTheDocument())
    fireEvent.doubleClick(screen.getByText('Found Song'))
    expect(spy).toHaveBeenCalledOnce()
    expect(spy).toHaveBeenCalledWith([stubTrack], 0)
    spy.mockRestore()
  })

  it('merges library and external tracks into a single Songs section, library first', async () => {
    let inst: { onmessage: ((ev: { data: string }) => void) | null; onerror: (() => void) | null; close(): void } | null = null
    class StubES {
      onmessage: ((ev: { data: string }) => void) | null = null
      onerror: (() => void) | null = null
      constructor() { inst = this }
      close() {}
    }
    vi.stubGlobal('EventSource', StubES as unknown as typeof EventSource)

    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'found' } })
    await waitFor(() => expect(screen.getByText('Found Song')).toBeInTheDocument())
    await waitFor(() => expect(inst).not.toBeNull())

    act(() => {
      inst!.onmessage?.({
        data: JSON.stringify({
          source: 'spotify',
          status: 'ok',
          results: [
            {
              source: 'spotify',
              externalId: 'sp-ext',
              title: 'External Only Song',
              artist: 'B',
              album: 'B',
              durationMs: 200000,
              type: 'track',
              match: { status: 'not_in_library', libraryTrackId: '', method: 'none', confidence: 0 },
            },
          ],
        }),
      })
    })

    await waitFor(() => expect(screen.getByText('External Only Song')).toBeInTheDocument())

    // Exactly one "Songs" heading — the two old blocks are merged. (The
    // Segmented filter also has a "Songs" tab label, so scope to the heading role.)
    expect(screen.getAllByRole('heading', { name: 'Songs' })).toHaveLength(1)

    // Library row precedes the external row in DOM order.
    const libNode = screen.getByText('Found Song')
    const extNode = screen.getByText('External Only Song')
    expect(libNode.compareDocumentPosition(extNode) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    vi.unstubAllGlobals()
  })

  it('a failed source reads as unavailable and Retry repeats the search', async () => {
    let opened = 0
    let inst: { onmessage: ((ev: { data: string }) => void) | null } | null = null
    class StubES {
      onmessage: ((ev: { data: string }) => void) | null = null
      onerror: (() => void) | null = null
      constructor() { opened++; inst = this }
      close() {}
    }
    vi.stubGlobal('EventSource', StubES as unknown as typeof EventSource)

    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'found' } })
    await waitFor(() => expect(inst).not.toBeNull())
    act(() => {
      inst!.onmessage?.({ data: JSON.stringify({ source: 'deezer', status: 'error', results: [] }) })
    })

    expect(await screen.findByText('Deezer unavailable')).toBeInTheDocument()
    // A failed source has nothing to show or hide, so it is not a toggle.
    expect(screen.queryByRole('button', { name: /deezer results/i })).not.toBeInTheDocument()

    const before = opened
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(opened).toBe(before + 1))
    expect(screen.queryByText('Deezer unavailable')).not.toBeInTheDocument()

    vi.unstubAllGlobals()
  })

  it('does not show "No tracks found." when the library has songs and external has none', async () => {
    let inst: { onmessage: ((ev: { data: string }) => void) | null; onerror: (() => void) | null; close(): void } | null = null
    class StubES {
      onmessage: ((ev: { data: string }) => void) | null = null
      onerror: (() => void) | null = null
      constructor() { inst = this }
      close() {}
    }
    vi.stubGlobal('EventSource', StubES as unknown as typeof EventSource)

    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'found' } })
    await waitFor(() => expect(screen.getByText('Found Song')).toBeInTheDocument())
    await waitFor(() => expect(inst).not.toBeNull())

    act(() => inst!.onerror?.())

    await waitFor(() => expect(screen.queryByText('No results')).not.toBeInTheDocument())
    expect(screen.queryByText('No tracks found.')).not.toBeInTheDocument()

    vi.unstubAllGlobals()
  })

  it('a filter tab asks the sources for its own kind', async () => {
    const streams: { url: string; onmessage?: (ev: { data: string }) => void; onerror?: () => void }[] = []
    vi.stubGlobal('EventSource', class {
      url: string
      constructor(url: string) { this.url = url; streams.push(this) }
      close() {}
    } as unknown as typeof EventSource)

    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'found' } })
    await waitFor(() => expect(streams.at(-1)?.url).toContain('type=track'))

    fireEvent.click(screen.getByRole('tab', { name: 'Artists' }))
    await waitFor(() => expect(streams.at(-1)?.url).toContain('type=artist'))
    act(() => streams.at(-1)!.onmessage?.({
      data: JSON.stringify({ source: 'deezer', status: 'ok', results: [{ source: 'deezer', externalId: '7', title: 'Online Artist', artist: 'Online Artist', album: '', durationMs: 0, type: 'artist' }] }),
    }))
    expect(await screen.findByRole('button', { name: 'Online Artist' })).toBeInTheDocument()

    // Nothing of this kind anywhere: say so instead of a blank page.
    fireEvent.click(screen.getByRole('tab', { name: 'Playlists' }))
    await waitFor(() => expect(streams.at(-1)?.url).toContain('type=playlist'))
    act(() => streams.at(-1)!.onerror?.())
    expect(await screen.findByText('No results')).toBeInTheDocument()
    vi.unstubAllGlobals()
  })

  it('selecting the Albums filter hides both library and external song rows', async () => {
    let inst: { onmessage: ((ev: { data: string }) => void) | null; onerror: (() => void) | null; close(): void } | null = null
    class StubES {
      onmessage: ((ev: { data: string }) => void) | null = null
      onerror: (() => void) | null = null
      constructor() { inst = this }
      close() {}
    }
    vi.stubGlobal('EventSource', StubES as unknown as typeof EventSource)

    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'found' } })
    await waitFor(() => expect(screen.getByText('Found Song')).toBeInTheDocument())
    await waitFor(() => expect(inst).not.toBeNull())

    act(() => {
      inst!.onmessage?.({
        data: JSON.stringify({
          source: 'spotify',
          status: 'ok',
          results: [
            {
              source: 'spotify',
              externalId: 'sp-ext2',
              title: 'External Filter Song',
              artist: 'B',
              album: 'B',
              durationMs: 200000,
              type: 'track',
              match: { status: 'not_in_library', libraryTrackId: '', method: 'none', confidence: 0 },
            },
          ],
        }),
      })
    })
    await waitFor(() => expect(screen.getByText('External Filter Song')).toBeInTheDocument())

    fireEvent.click(screen.getByRole('tab', { name: /^Albums$/i }))

    expect(screen.queryByText('Found Song')).not.toBeInTheDocument()
    expect(screen.queryByText('External Filter Song')).not.toBeInTheDocument()

    vi.unstubAllGlobals()
  })

})


describe('Search (song downloaded from this page)', () => {
  let inst: { onmessage: ((ev: { data: string }) => void) | null } | null = null

  beforeEach(() => {
    inst = null
    postDownloadMock.mockClear()
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        new Response(JSON.stringify({ tracks: [], albums: [], artists: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      ),
    )
    class StubES {
      onmessage: ((ev: { data: string }) => void) | null = null
      onerror: (() => void) | null = null
      constructor() { inst = this }
      close() {}
    }
    vi.stubGlobal('EventSource', StubES as unknown as typeof EventSource)
  })
  afterEach(() => vi.unstubAllGlobals())

  // The search stream still says "not in library": it was captured before the
  // download finished.
  async function renderWithExternalResult() {
    render(wrap(<Search />))
    fireEvent.change(screen.getByPlaceholderText(/search your library/i), { target: { value: 'fresh' } })
    await waitFor(() => expect(inst).not.toBeNull())
    act(() => {
      inst!.onmessage?.({
        data: JSON.stringify({
          source: 'spotify',
          status: 'ok',
          results: [
            {
              source: 'spotify',
              externalId: 'sp-fresh',
              title: 'Fresh Download',
              artist: 'B',
              album: 'B',
              durationMs: 200000,
              type: 'track',
              match: { status: 'not_in_library', libraryTrackId: '', method: 'none', confidence: 0 },
            },
          ],
        }),
      })
    })
    await waitFor(() => expect(screen.getByText('Fresh Download')).toBeInTheDocument())
  }

  it('plays the library copy instead of downloading again once the download is linked', async () => {
    mockDownloadJobs['j1'] = {
      id: 'j1', status: 'completed', source: 'spotify', externalId: 'sp-fresh',
      libraryTrackId: 'lib-fresh', coverArtId: 'cov-fresh',
    }
    const spy = vi.spyOn(engine, 'playTrackList').mockImplementation(() => {})
    await renderWithExternalResult()

    fireEvent.doubleClick(screen.getByText('Fresh Download'))

    expect(postDownloadMock).not.toHaveBeenCalled()
    expect(spy).toHaveBeenCalledOnce()
    const [list, index] = spy.mock.calls[0]
    expect(index).toBe(0)
    expect(list[0]).toMatchObject({ id: 'lib-fresh', title: 'Fresh Download', coverArtId: 'cov-fresh' })
    spy.mockRestore()
  })

  it('does not start a second download while the library is still indexing the file', async () => {
    mockDownloadJobs['j1'] = { id: 'j1', status: 'completed', source: 'spotify', externalId: 'sp-fresh' }
    const spy = vi.spyOn(engine, 'playTrackList').mockImplementation(() => {})
    await renderWithExternalResult()

    fireEvent.doubleClick(screen.getByText('Fresh Download'))

    expect(postDownloadMock).not.toHaveBeenCalled()
    expect(spy).not.toHaveBeenCalled()
    spy.mockRestore()
  })

  it('still downloads a song that has never been downloaded', async () => {
    await renderWithExternalResult()
    fireEvent.doubleClick(screen.getByText('Fresh Download'))
    expect(postDownloadMock).toHaveBeenCalledOnce()
  })
})

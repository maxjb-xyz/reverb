import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import Browse from './Browse'
import { usePlayer } from '../lib/playerStore'
import { useToastStore } from '../lib/toastStore'
import { fakeLibrary } from '../test/fakeLibrary'
import { makeAlbum, makeTrack } from '../test/factories'

const start = vi.fn()
vi.mock('../components/radio/useStartRadio', () => ({ useStartRadio: () => ({ start, busy: false }) }))
vi.mock('../lib/useAlbumPalette', () => ({ useAlbumPalette: () => null }))

let lib: ReturnType<typeof fakeLibrary>
const playTrackList = vi.fn()

beforeEach(() => {
  lib = fakeLibrary({ albums: [makeAlbum({ name: 'Blue Train' })], tracks: [makeTrack({ id: 't1', title: 'Moment' }), makeTrack({ id: 't2', title: 'Lazy Bird' })] })
  lib.other = {
    genres: { genres: [{ key: 'hard bop', label: 'Hard Bop', tracks: 1, albums: 1, coverArtId: 'c' }] },
    decades: { decades: [{ decade: 1950, tracks: 1200, albums: 90, coverArtId: '' }] },
    moods: { moods: [{ key: 'calm', label: 'Calm', description: 'Soft songs', tracks: 20, coverArtId: '' }] },
  }
  usePlayer.setState({ playTrackList })
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

function open(path: string) {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 30_000 } } })}>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/browse/:kind/:key" element={<Browse />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('Browse page', () => {
  it('shows the albums and songs of a genre', async () => {
    open('/browse/genre/hard%20bop')
    expect(await screen.findByRole('heading', { name: 'Hard Bop' })).toBeInTheDocument()
    expect(screen.getByText('1 song')).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'Blue Train' })).toBeInTheDocument()
    expect(lib.queries('albums')).toEqual(['sort=added&genre=hard+bop&limit=60'])

    fireEvent.click(screen.getByRole('tab', { name: 'Songs' }))
    expect(await screen.findByText('Moment')).toBeInTheDocument()
    fireEvent.change(screen.getByRole('combobox', { name: 'Sort songs' }), { target: { value: 'year' } })
    await waitFor(() => expect(lib.queries('tracks').at(-1)).toBe('sort=year&genre=hard+bop&limit=60'))
  })

  it('plays, shuffles and starts a radio station', async () => {
    open('/browse/genre/hard%20bop')
    fireEvent.click(await screen.findByRole('button', { name: 'Play Hard Bop' }))
    await waitFor(() => expect(playTrackList).toHaveBeenCalledTimes(1))
    expect(playTrackList.mock.calls[0].slice(1)).toEqual([0, { kind: 'browse', id: 'genre:hard bop' }])
    expect(lib.queries('tracks').at(-1)).toBe('sort=artist&genre=hard+bop&limit=500')

    fireEvent.click(screen.getByRole('button', { name: 'Shuffle' }))
    await waitFor(() => expect(playTrackList).toHaveBeenCalledTimes(2))
    expect(lib.queries('tracks').at(-1)).toBe('sort=random&genre=hard+bop&limit=200')

    fireEvent.click(screen.getByRole('button', { name: 'Radio' }))
    expect(start).toHaveBeenCalledWith({ kind: 'genre', id: 'hard bop' })
  })

  it('says so when the songs to play cannot be loaded', async () => {
    const push = vi.fn()
    useToastStore.setState({ push })
    open('/browse/genre/hard%20bop')
    const play = await screen.findByRole('button', { name: 'Play Hard Bop' })
    lib.other.tracks = 500
    fireEvent.click(play)
    await waitFor(() => expect(push).toHaveBeenCalledWith("Couldn't start playing", 'error'))
    expect(playTrackList).not.toHaveBeenCalled()
  })

  it('has pages for decades and moods, without radio', async () => {
    open('/browse/decade/1950')
    expect(await screen.findByRole('heading', { name: '1950s' })).toBeInTheDocument()
    await waitFor(() => expect(lib.queries('albums')).toEqual(['sort=added&decade=1950&limit=60']))
    expect(screen.queryByRole('button', { name: 'Radio' })).not.toBeInTheDocument()
    open('/browse/mood/calm')
    expect(await screen.findByText('Soft songs')).toBeInTheDocument()
    await waitFor(() => expect(lib.queries('albums').at(-1)).toBe('sort=added&mood=calm&limit=60'))
  })

  it('tells apart unknown, not indexed yet, and failed', async () => {
    open('/browse/genre/polka')
    expect(await screen.findByText('Not in your library')).toBeInTheDocument()
    lib.other.decades = 503
    open('/browse/decade/1950')
    expect(await screen.findByText('Your library is still being indexed')).toBeInTheDocument()
    lib.other.moods = 500
    open('/browse/mood/calm')
    expect(await screen.findByText("Couldn't load this page")).toBeInTheDocument()
    lib.other.moods = { moods: [{ key: 'calm', label: 'Calm', description: '', tracks: 20, coverArtId: '' }] }
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('heading', { name: 'Calm' })).toBeInTheDocument()
  })
})

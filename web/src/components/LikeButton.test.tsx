import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { makeTrack } from '../test/factories'

const putLike = vi.fn()
const deleteLike = vi.fn()
const getLikes = vi.fn()
vi.mock('../lib/likesApi', async (orig) => {
  const actual = await orig<typeof import('../lib/likesApi')>()
  return {
    ...actual,
    putLike: (...a: unknown[]) => putLike(...a),
    deleteLike: (...a: unknown[]) => deleteLike(...a),
    lookupLikes: () => Promise.resolve({}),
    useLikedSongCount: () => getLikes(),
  }
})
vi.mock('../lib/useAlbumPalette', () => ({ useAlbumPalette: vi.fn(() => null) }))
vi.mock('../lib/peaksApi', () => ({ usePeaks: vi.fn(() => ({ data: null })) }))
vi.mock('../lib/lyricsApi', () => ({ useLyrics: vi.fn(() => ({ data: null })) }))

import { pageLikeRef } from '../lib/likesApi'
import type { LikeRef } from '../lib/likesApi'
import { resetLikes } from '../lib/likesStore'
import { usePlayer } from '../lib/playerStore'
import { useUI } from '../lib/uiStore'
import { CommandPalette } from './CommandPalette'
import { LikedSongsEntry } from './LikedSongsEntry'
import { NowPlayingOverlay } from './NowPlayingOverlay'
import { PlayerBar } from './shell/PlayerBar'
import { TrackRow } from './ui/TrackRow'

const song = makeTrack({ id: 'x', title: 'Xtal' })
const wrap = (ui: React.ReactNode) =>
  render(<QueryClientProvider client={new QueryClient()}><MemoryRouter>{ui}</MemoryRouter></QueryClientProvider>)
const heart = () => screen.getByRole('button', { name: 'Like Xtal' })

beforeEach(() => {
  vi.clearAllMocks()
  resetLikes()
  putLike.mockImplementation((r: LikeRef) => Promise.resolve({ ...r, key: 'trk_x', likedAt: 1 }))
  deleteLike.mockResolvedValue(null)
  act(() => usePlayer.getState().playTrackList([song], 0))
})

describe('hearts', () => {
  it('likes from a row without playing it, and the menu agrees', async () => {
    const onPlay = vi.fn()
    wrap(<TrackRow track={song} onPlay={onPlay} />)
    expect(heart()).toHaveAttribute('aria-pressed', 'false')
    fireEvent.click(heart())
    fireEvent.doubleClick(heart())
    expect(heart()).toHaveAttribute('aria-pressed', 'true')
    expect(putLike).toHaveBeenCalledWith(expect.objectContaining({ kind: 'track', libraryId: 'x', title: 'Xtal' }))
    expect(onPlay).not.toHaveBeenCalled()
    await act(async () => {})
    fireEvent.click(screen.getByRole('button', { name: 'More for Xtal' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Remove from Liked Songs' }))
    expect(screen.queryByRole('menu')).toBeNull()
    await waitFor(() => expect(deleteLike).toHaveBeenCalledWith('track', 'trk_x', 'x'))
    expect(heart()).toHaveAttribute('aria-pressed', 'false')
  })

  it('likes a song that is not in the library by its source id', async () => {
    const ref: LikeRef = { kind: 'track', source: 'spotify', externalId: 'e1', title: 'Xtal' }
    wrap(<TrackRow track={{ ...song, id: '' }} likeRef={ref} onPlay={() => {}} />)
    fireEvent.click(heart())
    await act(async () => {})
    expect(putLike).toHaveBeenCalledWith(ref)
  })

  it('shows no heart on a row with nothing to like', () => {
    wrap(<TrackRow track={{ ...song, id: '' }} onPlay={() => {}} />)
    expect(screen.queryByRole('button', { name: /^Like/ })).toBeNull()
  })

  it('is on the player bar and answers to L, but not to Ctrl+L or typing', async () => {
    wrap(<><input aria-label="box" /><PlayerBar /></>)
    fireEvent.keyDown(document.body, { key: 'l', ctrlKey: true })
    fireEvent.keyDown(screen.getByLabelText('box'), { key: 'l' })
    expect(putLike).not.toHaveBeenCalled()
    fireEvent.keyDown(document.body, { key: 'l' })
    expect(heart()).toHaveAttribute('aria-pressed', 'true')
    await act(async () => {})
  })

  it('is on the phone player', async () => {
    act(() => useUI.setState({ nowPlayingOpen: true } as never))
    wrap(<NowPlayingOverlay />)
    fireEvent.click(heart())
    expect(heart()).toHaveAttribute('aria-pressed', 'true')
    await act(async () => {})
  })

  it('is in the command palette', async () => {
    wrap(<CommandPalette />)
    fireEvent.keyDown(window, { key: 'k', metaKey: true })
    fireEvent.click(screen.getByRole('option', { name: /Like or unlike this song/ }))
    await waitFor(() => expect(putLike).toHaveBeenCalledWith(expect.objectContaining({ libraryId: 'x' })))
  })
})

describe('pageLikeRef', () => {
  it('names a page by its library id, its source id, or both', () => {
    expect(pageLikeRef('album', { source: 'library', id: 'al', name: 'A', artist: 'B' })).toEqual({ kind: 'album', libraryId: 'al', title: 'A', artist: 'B' })
    expect(pageLikeRef('artist', { source: 'spotify', id: 'sp', libraryId: 'ar', name: 'B' })).toEqual({
      kind: 'artist', libraryId: 'ar', source: 'spotify', externalId: 'sp', title: 'B',
    })
  })
})

describe('LikedSongsEntry', () => {
  it('shows how many songs there are', () => {
    getLikes.mockReturnValue(1)
    wrap(<LikedSongsEntry />)
    expect(screen.getByRole('button', { name: 'Liked Songs' })).toHaveTextContent('1 song')
  })
})

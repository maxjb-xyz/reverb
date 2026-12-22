import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { makeTrack } from '../test/factories'
import type { Like, LikesPage } from '../lib/likesApi'

const getLikes = vi.fn()
const deleteLike = vi.fn()
vi.mock('../lib/likesApi', async (orig) => ({
  ...(await orig<typeof import('../lib/likesApi')>()),
  getLikes: (...a: unknown[]) => getLikes(...a),
  deleteLike: (...a: unknown[]) => deleteLike(...a),
  lookupLikes: () => Promise.resolve({}),
}))
vi.mock('../components/download/DownloadAction', () => ({ DownloadAction: () => <button type="button">Download</button> }))

import { resetLikes } from '../lib/likesStore'
import { getPlayContext, setPlayContext } from '../lib/playContext'
import { usePlayer } from '../lib/playerStore'
import { useToastStore } from '../lib/toastStore'
import LikedSongs from './LikedSongs'

const like = (id: string): Like => ({
  kind: 'track', key: `trk_${id}`, libraryId: id, title: `Song ${id}`, likedAt: 1, track: makeTrack({ id, title: `Song ${id}` }),
})
const missing: Like = { kind: 'track', key: 'trk_m', source: 'spotify', externalId: 'm', title: 'Faraway', artist: 'B', likedAt: 1 }
const page = (items: Like[], nextCursor = '', total = items.length): LikesPage => ({ items, nextCursor, total })
const queue = () => usePlayer.getState().queue.map((t) => t.id)

async function open() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(<QueryClientProvider client={qc}><MemoryRouter><LikedSongs /></MemoryRouter></QueryClientProvider>)
  await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
}

beforeEach(() => {
  vi.clearAllMocks()
  resetLikes()
  useToastStore.setState({ toasts: [] })
  setPlayContext({ kind: 'other' })
  deleteLike.mockResolvedValue(null)
  act(() => {
    if (usePlayer.getState().shuffle) usePlayer.getState().toggleShuffle()
    usePlayer.getState().playTrackList([makeTrack({ id: 'before' })], 0)
  })
})

describe('Liked Songs', () => {
  it('plays the list from the row, as "liked"', async () => {
    getLikes.mockResolvedValue(page([like('a'), missing, like('b')]))
    await open()
    expect(screen.getByText('3 songs')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Play Song b' }))
    expect(queue()).toEqual(['a', 'b'])
    expect(usePlayer.getState().current?.id).toBe('b')
    expect(getPlayContext()).toEqual({ kind: 'liked' })
  })

  it('shuffles', async () => {
    getLikes.mockResolvedValue(page([like('a'), like('b')]))
    await open()
    fireEvent.click(screen.getByRole('button', { name: 'Shuffle' }))
    expect(usePlayer.getState().shuffle).toBe(true)
    expect(queue()).toEqual(['a', 'b'])
  })

  it('starts with the songs loaded and queues the rest of the list', async () => {
    getLikes.mockImplementation((_k: string, cursor: string) => Promise.resolve(cursor ? page([like('c')], '', 3) : page([like('a'), like('b')], 'next', 3)))
    await open()
    fireEvent.click(screen.getByRole('button', { name: 'Play Liked Songs' }))
    expect(queue()).toEqual(['a', 'b'])
    await waitFor(() => expect(queue()).toEqual(['a', 'b', 'c']))
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    expect(await screen.findByText('Song c')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
  })

  it('queues the rest once when Play is pressed twice, and not after something else started', async () => {
    getLikes.mockImplementation((_k: string, cursor: string) => Promise.resolve(cursor ? page([like('c')], '', 2) : page([like('a')], 'next', 2)))
    await open()
    const play = screen.getByRole('button', { name: 'Play Liked Songs' })
    fireEvent.click(play)
    fireEvent.click(play)
    await act(() => new Promise<void>((r) => setTimeout(r, 20)))
    expect(queue()).toEqual(['a', 'c'])
    fireEvent.click(play)
    act(() => usePlayer.getState().playTrackList([makeTrack({ id: 'z' })], 0, { kind: 'album' }))
    await act(() => new Promise<void>((r) => setTimeout(r, 20)))
    expect(queue()).toEqual(['z'])
  })

  it('adds the whole list to the queue', async () => {
    getLikes.mockImplementation((_k: string, cursor: string) => Promise.resolve(cursor ? page([like('c')], '', 2) : page([like('a')], 'next', 2)))
    await open()
    fireEvent.click(screen.getByRole('button', { name: 'More for Liked Songs' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Add to queue' }))
    await waitFor(() => expect(queue()).toEqual(['before', 'a', 'c']))
  })

  it('takes an unliked song away at once and brings it back if that fails', async () => {
    getLikes.mockResolvedValue(page([like('a'), like('b')]))
    let fail!: (e: Error) => void
    deleteLike.mockReturnValueOnce(new Promise((_, r) => { fail = r }))
    await open()
    fireEvent.click(screen.getByRole('button', { name: 'Like Song a' }))
    expect(screen.queryByText('Song a')).toBeNull()
    expect(screen.getByText('1 song')).toBeInTheDocument()
    await act(async () => fail(new Error('x')))
    expect(screen.getByText('Song a')).toBeInTheDocument()
    expect(useToastStore.getState().toasts.at(-1)?.kind).toBe('error')
  })

  it('offers to download a song that is not in the library, and to unlike it', async () => {
    getLikes.mockResolvedValue(page([missing]))
    await open()
    expect(screen.getByRole('button', { name: 'Download' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Play Liked Songs' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Like Faraway' }))
    await waitFor(() => expect(deleteLike).toHaveBeenCalledWith('track', 'trk_m', undefined))
    expect(screen.getByText('No liked songs yet')).toBeInTheDocument()
  })

  it('says when there is nothing, and when loading failed', async () => {
    getLikes.mockRejectedValueOnce(new Error('x')).mockResolvedValue(page([]))
    await open()
    expect(screen.getByText("Couldn't load your liked songs")).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('No liked songs yet')).toBeInTheDocument()
  })
})

import { act, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useLikes } from '../lib/likesStore'
import { usePlayer } from '../lib/playerStore'
import { testTrack as track } from '../lib/testTrack'
import { useTrackMenu, type TrackMenuRequest } from '../lib/trackMenuStore'
import { TrackMenuHost } from './TrackMenuHost'

const navigate = vi.fn()
vi.mock('react-router-dom', async (orig) => ({ ...(await orig<typeof import('react-router-dom')>()), useNavigate: () => navigate }))

function open(req: Partial<TrackMenuRequest>) {
  render(<QueryClientProvider client={new QueryClient()}><MemoryRouter><TrackMenuHost /></MemoryRouter></QueryClientProvider>)
  act(() => useTrackMenu.getState().show({ tracks: [track('9')], x: 10, y: 10, ...req }))
}
const pick = (name: string) => fireEvent.click(screen.getByRole('menuitem', { name }))
const queue = () => usePlayer.getState().queue.map((t) => t.id)

beforeEach(() => {
  navigate.mockReset()
  useTrackMenu.setState({ open: null })
  useLikes.setState({ tracks: [], ids: new Set() })
  act(() => usePlayer.getState().playTrackList([track('1'), track('2')], 0))
})

describe('TrackMenuHost', () => {
  it('plays next and queues, keeping queued songs in the order they were added', () => {
    open({})
    pick('Play next')
    expect(screen.queryByRole('menu')).toBeNull()
    expect(queue()).toEqual(['1', '9', '2'])
    act(() => useTrackMenu.getState().show({ tracks: [track('7'), track('8')], title: 'Album', x: 0, y: 0 }))
    pick('Add to queue')
    expect(queue()).toEqual(['1', '9', '7', '8', '2'])
  })

  it('goes to the artist, or where the row says', () => {
    open({ artistTo: '/artist/spotify/x' })
    pick('Go to artist')
    expect(navigate).toHaveBeenCalledWith('/artist/spotify/x')
    act(() => useTrackMenu.getState().show({ tracks: [track('9')], x: 0, y: 0 }))
    pick('Go to album')
    expect(navigate).toHaveBeenCalledWith('/album/library/al')
  })

  it('likes the song', () => {
    const setLiked = vi.fn().mockResolvedValue(undefined)
    useLikes.setState({ setLiked })
    open({})
    pick('Add to Liked Songs')
    expect(setLiked).toHaveBeenCalledWith([track('9')], true)
  })

  it('a whole album has no radio or go-to entries', () => {
    open({ tracks: [track('7'), track('8')], title: 'Album' })
    expect(screen.getAllByRole('menuitem').map((e) => e.textContent)).toEqual(['Play next', 'Add to queue', 'Add all to Liked Songs', 'Add to playlist…'])
  })

  it('moves with the arrow keys and closes with Escape', () => {
    open({})
    expect(screen.getByRole('menuitem', { name: 'Play next' })).toHaveFocus()
    fireEvent.keyDown(document, { key: 'ArrowDown' })
    expect(screen.getByRole('menuitem', { name: 'Add to queue' })).toHaveFocus()
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(screen.queryByRole('menu')).toBeNull()
  })
})

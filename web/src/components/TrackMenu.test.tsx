import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { makeTrack } from '../test/factories'
import { handlePlaybackFrame, resetPlaybackSession, setPlaybackTransport } from '../lib/playbackSession'
import { usePlayer } from '../lib/playerStore'
import { useToastStore } from '../lib/toastStore'
import { QueueMenu } from './QueueMenu'
import { TrackRow } from './ui/TrackRow'

const navigate = vi.fn()
vi.mock('react-router-dom', async (orig) => ({ ...(await orig<typeof import('react-router-dom')>()), useNavigate: () => navigate }))
vi.mock('./AddToPlaylistMenu', () => ({ AddToPlaylistMenu: () => <div>playlist-dialog</div> }))

const song = makeTrack({ id: 'x', title: 'Xtal', artistId: 'ar9', albumId: 'al9' })
const queue = () => usePlayer.getState().queue.map((t) => t.id)
const toast = () => useToastStore.getState().toasts.at(-1)?.message

beforeEach(() => {
  navigate.mockClear()
  useToastStore.setState({ toasts: [] })
  act(() => usePlayer.getState().playTrackList([makeTrack({ id: '1' }), makeTrack({ id: '2' })], 0))
})

function openRow(props: Partial<React.ComponentProps<typeof TrackRow>> = {}) {
  const onPlay = vi.fn()
  render(<MemoryRouter><TrackRow track={song} onPlay={onPlay} {...props} /></MemoryRouter>)
  const button = screen.getByRole('button', { name: 'More for Xtal' })
  fireEvent.click(button)
  return { onPlay, button }
}
const item = (name: string) => screen.getByRole('menuitem', { name })
const key = (k: string, opts = {}) => fireEvent.keyDown(document.activeElement!, { key: k, ...opts })

describe('track menu', () => {
  it('plays next and adds to the queue, with a toast, without playing the row', () => {
    const { onPlay, button } = openRow()
    fireEvent.click(item('Play next'))
    expect(queue()).toEqual(['1', 'x', '2'])
    expect(toast()).toBe('Playing next: "Xtal"')
    expect(screen.queryByRole('menu')).toBeNull()
    fireEvent.click(button)
    fireEvent.doubleClick(item('Add to queue'))
    fireEvent.click(item('Add to queue'))
    expect(queue()).toEqual(['1', 'x', '2', 'x'])
    expect(toast()).toBe('Added "Xtal" to the queue')
    expect(onPlay).not.toHaveBeenCalled()
  })

  it('opens the playlist dialog and goes to the artist and album', () => {
    const { button } = openRow()
    fireEvent.click(item('Add to playlist'))
    expect(screen.getByText('playlist-dialog')).toBeInTheDocument()
    fireEvent.click(button)
    fireEvent.click(item('Go to artist'))
    expect(navigate).toHaveBeenCalledWith('/artist/library/ar9')
    fireEvent.click(button)
    fireEvent.click(item('Go to album'))
    expect(navigate).toHaveBeenCalledWith('/album/library/al9')
  })

  it('works from the keyboard and gives focus back', () => {
    const { button } = openRow()
    expect(item('Play next')).toHaveFocus()
    key('ArrowDown')
    expect(item('Add to queue')).toHaveFocus()
    key('End')
    expect(item('Go to album')).toHaveFocus()
    key('ArrowDown')
    expect(item('Play next')).toHaveFocus()
    key('ArrowUp')
    expect(item('Go to album')).toHaveFocus()
    key('Home')
    key('Tab', { shiftKey: true })
    expect(item('Go to album')).toHaveFocus()
    key('Escape')
    expect(screen.queryByRole('menu')).toBeNull()
    expect(button).toHaveFocus()
  })

  it('Enter on a button inside the row does not play the row', () => {
    const { onPlay, button } = openRow()
    fireEvent.keyDown(button, { key: 'Enter' })
    expect(onPlay).not.toHaveBeenCalled()
  })

  it('leaves out the album link on an album page, and queueing for songs not owned', () => {
    openRow({ variant: 'album', queueable: false })
    expect(screen.queryByRole('menuitem', { name: 'Go to album' })).toBeNull()
    expect(screen.queryByRole('menuitem', { name: 'Play next' })).toBeNull()
    expect(item('Add to playlist')).toBeInTheDocument()
    expect(item('Add to Liked Songs')).toHaveFocus()
  })

  it('is not there for a track without an id', () => {
    render(<MemoryRouter><TrackRow track={{ ...song, id: '' }} onPlay={() => {}} /></MemoryRouter>)
    expect(screen.queryByRole('button', { name: /more for/i })).toBeNull()
  })
})

describe('queue menu for an album or mix', () => {
  const songs = [song, makeTrack({ id: 'y' })]

  it('queues every song in order', () => {
    render(<QueueMenu name="SAW" tracks={songs} />)
    const button = screen.getByRole('button', { name: 'More for SAW' })
    fireEvent.click(button)
    fireEvent.click(item('Play next'))
    expect(queue()).toEqual(['1', 'x', 'y', '2'])
    expect(toast()).toBe('Playing next: 2 songs')
    expect(button).toHaveFocus()
    fireEvent.click(button)
    fireEvent.click(item('Add to queue'))
    expect(queue()).toEqual(['1', 'x', 'y', '2', 'x', 'y'])
  })

  it('is disabled with nothing to queue', () => {
    render(<QueueMenu name="SAW" tracks={[]} />)
    expect(screen.getByRole('button')).toBeDisabled()
  })

  it('says so when the device playing is too old to play next', () => {
    const sent: Array<{ type: string; payload: unknown }> = []
    act(() => {
      setPlaybackTransport((f) => sent.push(f))
      handlePlaybackFrame('playback.session', { devices: [{ id: 'old', name: 'Old', kind: 'web' }], activeDeviceId: 'old', state: null, serverTime: Date.now() })
    })
    render(<QueueMenu name="SAW" tracks={songs} />)
    fireEvent.click(screen.getByRole('button'))
    fireEvent.click(item('Play next'))
    expect(toast()).toMatch(/end of the queue.*older version/)
    expect(sent.filter((f) => f.type === 'playback.command')).toHaveLength(2)
    act(() => resetPlaybackSession())
  })
})

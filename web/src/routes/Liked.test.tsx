import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useLikes, type LikedTrack } from '../lib/likesStore'
import { usePlayer } from '../lib/playerStore'
import { testTrack } from '../lib/testTrack'
import Liked from './Liked'

const liked = (id: string, over: Partial<LikedTrack> = {}): LikedTrack => ({ ...testTrack(id), likedAt: 1, ...over })
const show = () => render(<MemoryRouter><Liked /></MemoryRouter>)

beforeEach(() => useLikes.setState({ tracks: null, ids: new Set(), error: false }))

describe('Liked Songs', () => {
  it('skips songs that left the library when playing', () => {
    useLikes.setState({ tracks: [liked('1'), liked('2', { missing: true }), liked('3')] })
    show()
    expect(screen.getByText('3 songs')).toBeInTheDocument()
    expect(screen.getByText(/No longer in your library/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Play Song 3' }))
    expect(usePlayer.getState().queue.map((t) => t.id)).toEqual(['1', '3'])
    expect(usePlayer.getState().current?.id).toBe('3')
  })

  it('filters, and says so when nothing matches', () => {
    useLikes.setState({ tracks: [liked('1'), liked('2')] })
    show()
    const box = screen.getByRole('searchbox', { name: 'Filter liked songs' })
    fireEvent.change(box, { target: { value: 'song 2' } })
    expect(screen.queryByText('Song 1')).toBeNull()
    fireEvent.change(box, { target: { value: 'zzz' } })
    expect(screen.getByText('No matches')).toBeInTheDocument()
  })

  it('tells an empty list from one that failed to load', () => {
    useLikes.setState({ tracks: [] })
    const { unmount } = show()
    expect(screen.getByText('No liked songs yet')).toBeInTheDocument()
    unmount()
    const load = vi.fn()
    useLikes.setState({ tracks: null, error: true, load })
    show()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(load).toHaveBeenCalled()
  })
})

import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { usePlayer } from '../../lib/playerStore'
import { testTrack } from '../../lib/testTrack'
import { SongsView } from './SongsView'

const getSongs = vi.hoisted(() => vi.fn())
vi.mock('../../lib/libraryApi', async (orig) => ({ ...(await orig<typeof import('../../lib/libraryApi')>()), getSongs }))

const TOTAL = 2500
const show = (query = '') => render(
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    <MemoryRouter><SongsView query={query} sort="title" onError={<p>broken</p>} /></MemoryRouter>
  </QueryClientProvider>,
)

beforeEach(() => {
  getSongs.mockReset().mockImplementation(async ({ offset = 0, limit }: { offset?: number; limit: number }) => ({
    total: TOTAL, indexing: false, tracks: Array.from({ length: Math.min(limit, TOTAL - offset) }, (_, i) => testTrack(String(offset + i))),
  }))
})

describe('SongsView', () => {
  it('draws and fetches only part of a big library', async () => {
    show()
    expect(await screen.findByText('Song 0')).toBeInTheDocument()
    expect(screen.getByText('2,500 songs')).toBeInTheDocument()
    expect(screen.getByTestId('songs-list').style.height).toBe(`${TOTAL * 56}px`)
    expect(screen.queryByText('Song 99')).toBeNull()
    expect(getSongs).toHaveBeenCalledTimes(1)
  })

  it('playing a song queues the ones after it too', async () => {
    show()
    await screen.findByText('Song 5')
    fireEvent.click(screen.getByRole('button', { name: 'Play Song 5' }))
    await vi.waitFor(() => expect(usePlayer.getState().current?.id).toBe('5'))
    expect(usePlayer.getState().queue).toHaveLength(500)
  })

  it('says when the library is still being read, is empty, or failed', async () => {
    getSongs.mockResolvedValueOnce({ total: 0, tracks: [], indexing: true })
    const a = show()
    expect(await screen.findByText('Reading your library')).toBeInTheDocument()
    a.unmount()
    getSongs.mockResolvedValueOnce({ total: 0, tracks: [], indexing: false })
    const b = show('zz')
    expect(await screen.findByText('No matches')).toBeInTheDocument()
    b.unmount()
    getSongs.mockRejectedValueOnce(new Error('x'))
    show()
    expect(await screen.findByText('broken')).toBeInTheDocument()
  })
})

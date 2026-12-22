import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { SharePlaylistDialog } from './SharePlaylistDialog'
import type { SyncedPlaylist } from '../../lib/types'

const playlist: SyncedPlaylist = {
  id: 'p1', source: 'local', externalId: 'p1', name: 'Mix', mode: 'once', syncEnabled: false,
  syncIntervalSec: 0, autoDownload: false, lastSyncedAt: 0, trackCount: 1, ownerId: 'ann',
}

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

/** Serves the API; `over` replaces an answer by "METHOD /path". */
function setup(over: Record<string, () => Response> = {}, props: Partial<SyncedPlaylist> = {}) {
  const puts: unknown[] = []
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    const key = `${init?.method ?? 'GET'} ${url.replace('/api/v1', '')}`
    if (init?.method === 'PUT') puts.push(JSON.parse(String(init.body)))
    if (over[key]) return over[key]()
    if (key === 'GET /people') return json([{ id: 'ann', username: 'ann' }, { id: 'bea', username: 'bea' }, { id: 'cat', username: 'cat' }])
    return json({ everyone: false, members: [{ id: 'cat', username: 'cat', role: 'viewer' }] })
  })
  vi.stubGlobal('fetch', fetchMock)
  const onClose = vi.fn()
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <SharePlaylistDialog playlist={{ ...playlist, ...props }} onClose={onClose} />
    </QueryClientProvider>,
  )
  return { puts, onClose }
}

const save = () => screen.getByRole('button', { name: 'Save' })

describe('SharePlaylistDialog', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('adds people, changes what they can do, and saves', async () => {
    const { puts, onClose } = setup()
    const candidates = await screen.findByRole('list', { name: 'People to add' })
    // Not the owner, and not someone who is on the list already.
    expect(within(candidates).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual(['Add bea'])
    expect(save()).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: 'Add bea' }))
    expect(screen.getByRole('searchbox')).toHaveFocus()
    fireEvent.change(screen.getByRole('combobox', { name: 'What bea can do' }), { target: { value: 'collaborator' } })
    fireEvent.click(screen.getByRole('button', { name: 'Stop sharing with cat' }))
    fireEvent.click(screen.getByRole('switch', { name: /everyone/i }))
    fireEvent.click(save())

    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(puts).toEqual([{ everyone: true, members: [{ id: 'bea', role: 'collaborator' }] }])
  })

  it('filters by name', async () => {
    setup()
    fireEvent.change(await screen.findByRole('searchbox'), { target: { value: 'zoe' } })
    expect(screen.getByText('Nobody to add by that name.')).toBeInTheDocument()
  })

  it('offers no editing on a synced playlist', async () => {
    setup({}, { mode: 'synced' })
    await screen.findByText('cat')
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(screen.getByText(/follows its source/)).toBeInTheDocument()
  })

  it('stays open and says so when saving fails', async () => {
    const { onClose } = setup({ 'PUT /playlists/p1/sharing': () => json({ error: 'x' }, 400) })
    fireEvent.click(await screen.findByRole('switch', { name: /everyone/i }))
    fireEvent.click(save())
    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save")
    expect(onClose).not.toHaveBeenCalled()
    expect(save()).toBeEnabled()
  })

  it('can retry when sharing does not load', async () => {
    let broken = true
    setup({ 'GET /playlists/p1/sharing': () => (broken ? json({}, 500) : json({ everyone: true, members: [] })) })
    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't load")
    broken = false
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('switch', { name: /everyone/i })).toBeChecked()
  })

  it('says when there is nobody to share with', async () => {
    setup({ 'GET /people': () => json([]) })
    expect(await screen.findByText(/Nobody else has an account/)).toBeInTheDocument()
  })

  it('closes on Escape', async () => {
    const { onClose } = setup()
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(onClose).toHaveBeenCalled()
    await screen.findByText('cat')
  })
})

import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError } from '../../lib/api'
import type { AccountSession } from '../../lib/accountApi'

const listSessions = vi.fn()
const endSession = vi.fn()
vi.mock('../../lib/accountApi', () => ({
  SESSIONS_KEY: ['account', 'sessions'],
  listSessions: () => listSessions(),
  endSession: (id: string) => endSession(id),
}))

import { SignedInSection } from './SignedInSection'

const now = Math.floor(Date.now() / 1000)
function session(over: Partial<AccountSession>): AccountSession {
  return {
    id: 's1', deviceName: 'Chrome on macOS', deviceKind: 'web',
    createdAt: now - 86400, lastUsedAt: now, expiresAt: now + 86400, current: false, ...over,
  }
}
const here = session({ id: 'here', current: true })
const phone = session({ id: 'phone', deviceName: 'My iPhone', deviceKind: 'phone', lastUsedAt: now - 3 * 3600 })

function show() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(<QueryClientProvider client={qc}><SignedInSection /></QueryClientProvider>)
}

describe('SignedInSection', () => {
  beforeEach(() => {
    listSessions.mockReset().mockResolvedValue([here, phone])
    endSession.mockReset().mockResolvedValue(undefined)
  })

  it('shows a loading state, then each device with its last use', async () => {
    show()
    expect(screen.getByRole('status', { name: /loading sessions/i })).toBeInTheDocument()
    expect(await screen.findByText('My iPhone')).toBeInTheDocument()
    expect(screen.getByText(/last used 3h ago/i)).toBeInTheDocument()
  })

  it('marks this device and offers no sign-out button for it', async () => {
    show()
    const row = (await screen.findByText('Chrome on macOS')).closest('li')!
    expect(within(row).getByText('This device')).toBeInTheDocument()
    expect(within(row).queryByRole('button')).not.toBeInTheDocument()
  })

  it('signs a device out and reloads the list', async () => {
    show()
    const button = await screen.findByRole('button', { name: 'Sign out My iPhone' })
    listSessions.mockResolvedValue([here])
    fireEvent.click(button)
    await waitFor(() => expect(screen.queryByText('My iPhone')).not.toBeInTheDocument())
    expect(endSession).toHaveBeenCalledWith('phone')
  })

  it('treats an already ended session as done', async () => {
    endSession.mockRejectedValue(new ApiError('DELETE', '/x', 404))
    show()
    const button = await screen.findByRole('button', { name: 'Sign out My iPhone' })
    listSessions.mockResolvedValue([here])
    fireEvent.click(button)
    await waitFor(() => expect(screen.queryByText('My iPhone')).not.toBeInTheDocument())
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('says so when signing out fails, and keeps the row', async () => {
    endSession.mockRejectedValue(new ApiError('DELETE', '/x', 500))
    show()
    fireEvent.click(await screen.findByRole('button', { name: 'Sign out My iPhone' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/couldn't sign out My iPhone/i)
    expect(screen.getByText('My iPhone')).toBeInTheDocument()
  })

  it('offers a retry when the list fails to load', async () => {
    listSessions.mockRejectedValueOnce(new Error('down'))
    show()
    fireEvent.click(await screen.findByRole('button', { name: /try again/i }))
    expect(await screen.findByText('My iPhone')).toBeInTheDocument()
  })

  it('names sessions that have no device name', async () => {
    listSessions.mockResolvedValue([session({ deviceName: '' })])
    show()
    expect(await screen.findByRole('button', { name: 'Sign out Unknown device' })).toBeInTheDocument()
  })
})

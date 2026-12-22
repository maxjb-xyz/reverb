import { api } from './api'

/** PATCH /account/profile — change the current user's login name. */
export async function changeUsername(username: string): Promise<void> {
  await api.patch('/account/profile', { username })
}

/** POST /account/password — change the current user's password.
 *  Throws ApiError(400) if current password is wrong. */
export async function changePassword(current: string, next: string): Promise<void> {
  await api.post('/account/password', { current, new: next })
}

/** POST /account/logout-all — invalidate all other active sessions for this user. */
export async function logoutAll(): Promise<void> {
  await api.post('/account/logout-all')
}

/** One place the current user is signed in. Times are unix seconds. */
export interface AccountSession {
  id: string
  /** Empty for sessions from before Reverb kept device names. */
  deviceName: string
  deviceKind: string
  createdAt: number
  lastUsedAt: number
  expiresAt: number
  /** The session this page is using. */
  current: boolean
}

export const SESSIONS_KEY = ['account', 'sessions'] as const

/** GET /account/sessions — where the current user is signed in. */
export async function listSessions(): Promise<AccountSession[]> {
  return (await api.get<{ sessions: AccountSession[] }>('/account/sessions')).sessions
}

/** DELETE /account/sessions/{id} — sign one device out. */
export async function endSession(id: string): Promise<void> {
  await api.del(`/account/sessions/${encodeURIComponent(id)}`)
}

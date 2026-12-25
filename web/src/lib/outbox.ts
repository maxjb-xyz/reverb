// Plays and listens that couldn't be sent because the server was out of reach.
// They are kept on this device, stamped with when they happened, and sent when
// the connection is back.

import { api, ApiError } from './api'

const KEY = 'reverb.outbox.v1'
const MAX = 500

interface Entry {
  userId: string
  path: string
  body: unknown
}

let user = ''
let flushing = false

function read(): Entry[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(KEY) ?? '[]')
    return Array.isArray(v) ? (v as Entry[]) : []
  } catch {
    return []
  }
}

function write(entries: Entry[]) {
  try {
    if (entries.length === 0) localStorage.removeItem(KEY)
    else localStorage.setItem(KEY, JSON.stringify(entries.slice(-MAX)))
  } catch {
    // full or blocked storage: history is a nicety
  }
}

/** True for failures worth trying again later: no answer, or a gateway's. */
export function isUnreachable(e: unknown): boolean {
  return e instanceof ApiError ? [502, 503, 504].includes(e.status) : e instanceof TypeError
}

/** Keep a POST for later. */
export function keepForLater(path: string, body: unknown): void {
  if (!user) return
  write([...read(), { userId: user, path, body }])
}

export async function flushOutbox(): Promise<void> {
  if (flushing || !user) return
  flushing = true
  try {
    for (;;) {
      const entries = read()
      const i = entries.findIndex((e) => e.userId === user)
      if (i < 0) return
      try {
        await api.post(entries[i].path, entries[i].body)
      } catch (e) {
        if (isUnreachable(e) || (e instanceof ApiError && e.status === 401)) return
        // The server refused it: sending it again won't help.
      }
      const now = read()
      now.splice(i, 1)
      write(now)
    }
  } finally {
    flushing = false
  }
}

/** Send this user's kept entries now and whenever the connection returns. */
export function startOutbox(userId: string): () => void {
  user = userId
  void flushOutbox()
  const go = () => void flushOutbox()
  window.addEventListener('online', go)
  const timer = setInterval(go, 60_000)
  return () => {
    window.removeEventListener('online', go)
    clearInterval(timer)
    user = ''
  }
}

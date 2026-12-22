import { useAuthStore } from './authStore'
import type { PlayInput, PlayProgress } from './playApi'
import type { ListenInput } from './tasteApi'

// Plays and listens wait here until the server has them, so a bad connection,
// a closed tab or a restarting server loses nothing.
//
// Every report has its own id and the server counts an id once. Sending one
// again is therefore always safe: after a lost answer, or when two tabs empty
// the same outbox at the same time.
//
// Each report is its own localStorage key, so tabs never overwrite each other's
// list. Keys carry the user id and only the signed-in user's are sent. When
// storage is blocked or full, reports are kept in memory for as long as the tab
// lives.

const KEY_PREFIX = 'reverb.outbox.v1:'
/** The oldest reports are dropped beyond this many. */
export const MAX_ENTRIES = 500
/** Reports older than this are dropped. */
export const MAX_AGE_MS = 30 * 24 * 60 * 60 * 1000
const CHUNK = 50
const RETRY_BASE_MS = 5_000
const RETRY_MAX_MS = 5 * 60_000
/** A request that hangs this long is given up, so it cannot block the rest. */
const TIMEOUT_MS = 30_000
/** Plays whose final listened time may still come. */
const MAX_OPEN_PLAYS = 20

type Kind = 'play' | 'listen'
type PlayItem = PlayInput & { clientId: string }
type ListenItem = ListenInput & { clientId: string }

interface Entry {
  kind: Kind
  queuedAt: number
  item: PlayItem | ListenItem
}

interface Stored {
  key: string
  raw: string
  entry: Entry
}

interface BatchResult {
  index: number
  status: 'recorded' | 'duplicate' | 'rejected' | 'error'
}

const PATHS: Record<Kind, string> = { play: '/api/v1/plays/batch', listen: '/api/v1/listens/batch' }

// ── Storage ───────────────────────────────────────────────────────────────────

const memory = new Map<string, string>()

function storage(): Storage | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage
  } catch {
    return null // storage blocked (private mode, embedded contexts)
  }
}

function read(key: string): string | null {
  const held = memory.get(key)
  if (held !== undefined) return held
  try {
    return storage()?.getItem(key) ?? null
  } catch {
    return null
  }
}

function write(key: string, raw: string): void {
  try {
    const store = storage()
    if (store) {
      store.setItem(key, raw)
      memory.delete(key)
      return
    }
  } catch {
    // Full or disabled: fall through to memory.
  }
  memory.set(key, raw)
}

function remove(key: string): void {
  memory.delete(key)
  try {
    storage()?.removeItem(key)
  } catch {
    // Nothing to do. If it is sent again, the server knows it.
  }
}

// The colon ends the user part, so one user's prefix never matches another's.
const userPrefix = (userId: string) => `${KEY_PREFIX}${encodeURIComponent(userId)}:`
const keyFor = (userId: string, kind: Kind, clientId: string) => `${userPrefix(userId)}${kind}:${clientId}`

function parseEntry(raw: string | null): Entry | null {
  if (!raw) return null
  try {
    const e = JSON.parse(raw) as Partial<Entry> | null
    const ok =
      !!e && (e.kind === 'play' || e.kind === 'listen') && typeof e.queuedAt === 'number' && typeof e.item?.clientId === 'string'
    return ok ? (e as Entry) : null
  } catch {
    return null
  }
}

/** The user's waiting reports, oldest first, after dropping what is over the limits. */
function pending(userId: string): Stored[] {
  const prefix = userPrefix(userId)
  const keys = new Set([...memory.keys()].filter((k) => k.startsWith(prefix)))
  try {
    const store = storage()
    for (let i = 0; store && i < store.length; i++) {
      const k = store.key(i)
      if (k?.startsWith(prefix)) keys.add(k)
    }
  } catch {
    // Storage went away: memory is all there is.
  }
  const found: Stored[] = []
  for (const key of keys) {
    const raw = read(key)
    const entry = parseEntry(raw)
    if (raw && entry && Date.now() - entry.queuedAt <= MAX_AGE_MS) found.push({ key, raw, entry })
    else remove(key)
  }
  found.sort((a, b) => a.entry.queuedAt - b.entry.queuedAt)
  for (const s of found.splice(0, Math.max(0, found.length - MAX_ENTRIES))) remove(s.key)
  return found
}

/** How many reports wait for this user. */
export function outboxSize(userId: string): number {
  return pending(userId).length
}

// ── Sending ───────────────────────────────────────────────────────────────────

/** A new report id. crypto.randomUUID is missing on plain-http addresses. */
export function newClientId(): string {
  if (typeof crypto !== 'undefined') {
    if (typeof crypto.randomUUID === 'function') return crypto.randomUUID()
    if (typeof crypto.getRandomValues === 'function') {
      return [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, '0')).join('')
    }
  }
  const part = () => Math.random().toString(36).slice(2, 12).padEnd(10, '0')
  return `${Date.now().toString(36)}-${part()}${part()}`
}

function post(kind: Kind, userId: string | null, items: Entry['item'][], init: RequestInit): Promise<Response> {
  return fetch(PATHS[kind], {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    // userId lets the server refuse if the session is now someone else's,
    // for example after another user signed in in a second tab.
    body: JSON.stringify({ ...(userId ? { userId } : {}), items }),
    ...init,
  })
}

/** Worth another try: no answer, signed out, timed out, too many requests, server trouble. */
function isRetryable(status: number): boolean {
  return status < 400 || status >= 500 || status === 401 || status === 408 || status === 429
}

interface SendOutcome {
  retry: boolean
  recorded: number
  rejected: number
}

/** Sends one chunk and removes from the outbox whatever is settled. */
async function sendChunk(kind: Kind, userId: string, chunk: Stored[], init: RequestInit): Promise<SendOutcome> {
  const out: SendOutcome = { retry: false, recorded: 0, rejected: 0 }
  // A play may have been updated while the request was out. Then it stays, and
  // the newer version is sent.
  const settle = (s: Stored) => {
    if (read(s.key) === s.raw) remove(s.key)
    else if (read(s.key) !== null) out.retry = true
  }
  let results: BatchResult[] | undefined
  try {
    const res = await post(kind, userId, chunk.map((s) => s.entry.item), init)
    if (!res.ok) {
      if (isRetryable(res.status)) return { ...out, retry: true }
      chunk.forEach(settle)
      out.rejected = chunk.length
      return out
    }
    results = ((await res.json()) as { results?: BatchResult[] } | null)?.results
  } catch {
    return { ...out, retry: true } // offline, timed out, or not our server's answer (a Wi-Fi login page)
  }
  if (!Array.isArray(results)) return { ...out, retry: true }
  const byIndex = new Map(results.map((r) => [r.index, r.status]))
  chunk.forEach((s, i) => {
    const status = byIndex.get(i)
    if (status === 'recorded' || status === 'duplicate') out.recorded++
    else if (status === 'rejected') out.rejected++
    else {
      out.retry = true
      return
    }
    settle(s)
  })
  return out
}

export interface OutboxOptions {
  /** Called after plays reached the server, so stats can refresh. */
  onPlaysSent?: () => void
  /** Called when the server refused plays for good. */
  onPlaysRejected?: () => void
}

interface Runner {
  userId: string
  kick(): void
}

let runner: Runner | null = null

/**
 * Starts sending the user's outbox: at once, after every new report, when the
 * browser comes back online, and with growing pauses while the server cannot be
 * reached. Returns a function that stops it (on sign-out or user change).
 */
export function startOutbox(userId: string, options: OutboxOptions = {}): () => void {
  let stopped = false
  let running = false
  let again = false
  let failures = 0
  let timer: ReturnType<typeof setTimeout> | undefined
  const abort = new AbortController()

  async function pass(): Promise<boolean> {
    let retry = false
    const entries = pending(userId)
    for (const kind of ['play', 'listen'] as const) {
      const ofKind = entries.filter((s) => s.entry.kind === kind)
      for (let i = 0; i < ofKind.length && !stopped; i += CHUNK) {
        const timeout = new AbortController()
        const cancel = () => timeout.abort()
        const limit = setTimeout(cancel, TIMEOUT_MS)
        abort.signal.addEventListener('abort', cancel)
        const out = await sendChunk(kind, userId, ofKind.slice(i, i + CHUNK), { signal: timeout.signal })
        clearTimeout(limit)
        abort.signal.removeEventListener('abort', cancel)
        if (stopped) return false
        if (kind === 'play' && out.recorded > 0) options.onPlaysSent?.()
        if (kind === 'play' && out.rejected > 0) options.onPlaysRejected?.()
        retry ||= out.retry
      }
    }
    return retry
  }

  async function flush(): Promise<void> {
    if (stopped) return
    if (running) {
      again = true
      return
    }
    running = true
    clearTimeout(timer)
    let retry: boolean
    do {
      again = false
      retry = await pass()
    } while (again && !stopped)
    running = false
    if (stopped) return
    if (!retry) {
      failures = 0
      return
    }
    // Between half and all of 5 s, 10 s, 20 s ... up to 5 minutes.
    const wait = Math.min(RETRY_MAX_MS, RETRY_BASE_MS * 2 ** Math.min(failures++, 10))
    timer = setTimeout(() => void flush(), wait * (0.5 + Math.random() / 2))
  }

  const onOnline = () => {
    failures = 0
    void flush()
  }
  // Reports that could not be stored would be gone with the tab: try once more.
  const onPageHide = () => {
    const held = pending(userId).filter((s) => memory.has(s.key))
    for (const kind of ['play', 'listen'] as const) {
      const chunk = held.filter((s) => s.entry.kind === kind).slice(0, CHUNK)
      if (chunk.length > 0) void sendChunk(kind, userId, chunk, { keepalive: true })
    }
  }
  window.addEventListener('online', onOnline)
  window.addEventListener('pagehide', onPageHide)

  const self: Runner = { userId, kick: () => void flush() }
  runner = self
  void flush()

  return () => {
    stopped = true
    clearTimeout(timer)
    abort.abort()
    window.removeEventListener('online', onOnline)
    window.removeEventListener('pagehide', onPageHide)
    if (runner === self) runner = null
  }
}

/** Stores a report and gets it on its way. */
function enqueue(userId: string | null, entry: Entry, keepalive: boolean): void {
  if (!userId) {
    // Nobody to file it under yet, so nothing can be kept: one direct attempt.
    void post(entry.kind, null, [entry.item], { keepalive }).catch(() => {})
    return
  }
  const key = keyFor(userId, entry.kind, entry.item.clientId)
  const raw = JSON.stringify(entry)
  write(key, raw)
  if (keepalive) {
    // The page is closing. Only a keepalive request outlives it; if that fails
    // too, the stored copy goes out next time.
    void sendChunk(entry.kind, userId, [{ key, raw, entry }], { keepalive: true })
    return
  }
  pending(userId) // applies the limits
  if (runner?.userId === userId) runner.kick()
}

// ── What the trackers call ────────────────────────────────────────────────────

// Plays of this tab, so a final time can be sent even if the play itself has
// already left the outbox, and for the user who played it.
const openPlays = new Map<string, { userId: string | null; item: PlayItem }>()

const currentUser = () => useAuthStore.getState().me?.id ?? null

/** Queues a qualified play. Resolves to its client id, for queuePlayProgress. */
export async function queuePlay(input: PlayInput): Promise<string> {
  const item: PlayItem = {
    ...input,
    durationMs: Math.round(input.durationMs),
    msPlayed: Math.round(input.msPlayed),
    clientId: newClientId(),
  }
  const userId = currentUser()
  openPlays.set(item.clientId, { userId, item })
  if (openPlays.size > MAX_OPEN_PLAYS) openPlays.delete(openPlays.keys().next().value!)
  enqueue(userId, { kind: 'play', queuedAt: Date.now(), item }, false)
  return item.clientId
}

/**
 * Queues the final listened time of a play. The play is sent again under the
 * same id, and the server raises what it has. With keepalive the request
 * survives the page closing.
 */
export async function queuePlayProgress(clientId: string, p: PlayProgress, keepalive = false): Promise<void> {
  const open = openPlays.get(clientId)
  if (!open) return
  open.item = {
    ...open.item,
    msPlayed: Math.max(open.item.msPlayed, Math.round(p.msPlayed)),
    completed: open.item.completed || p.completed,
  }
  enqueue(open.userId, { kind: 'play', queuedAt: Date.now(), item: open.item }, keepalive)
}

/** Queues how a started track ended (a taste signal). */
export async function queueListen(input: ListenInput, opts: { keepalive?: boolean } = {}): Promise<void> {
  const item: ListenItem = { ...input, durationMs: Math.round(input.durationMs), clientId: newClientId() }
  enqueue(currentUser(), { kind: 'listen', queuedAt: Date.now(), item }, opts.keepalive ?? false)
}

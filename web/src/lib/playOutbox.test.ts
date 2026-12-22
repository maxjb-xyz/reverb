import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore, type Me } from './authStore'
import {
  MAX_AGE_MS,
  MAX_ENTRIES,
  newClientId,
  outboxSize,
  queueListen,
  queuePlay,
  queuePlayProgress,
  startOutbox,
  type OutboxOptions,
} from './playOutbox'
import type { PlayInput } from './playApi'
import type { ListenInput } from './tasteApi'

const play = (title = 'Hurt'): PlayInput => ({
  libraryTrackId: 'l1', title, artist: 'Johnny Cash', album: 'IV', durationMs: 218000, msPlayed: 109000.4,
  completed: false, playedAt: 1_800_000_000,
})
const listen: ListenInput = {
  libraryTrackId: 'l1', title: 'Hurt', artist: 'Johnny Cash', album: 'IV', durationMs: 218000, msPlayed: 4000,
  outcome: 'skip_early', contextKind: 'album', startedAt: 1_800_000_000,
}

type Item = { clientId: string; title: string; msPlayed: number; completed?: boolean }
interface Sent { path: string; userId?: string; items: Item[]; keepalive?: boolean }

let sent: Sent[]
let respond: (s: Sent) => Response | Promise<Response>
let stops: (() => void)[]

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })
const accept = (s: Sent) => json({ results: s.items.map((it, index) => ({ index, clientId: it.clientId, status: 'recorded', id: 'x' })) })

function signIn(id: string | null) {
  useAuthStore.setState({ me: id ? ({ id, username: id, capabilities: [] } as unknown as Me) : null })
}
function start(userId = 'u1', opts?: OutboxOptions) {
  const stop = startOutbox(userId, opts)
  stops.push(stop)
  return stop
}
/** Lets pending requests settle without moving the retry timers. */
const settle = () => vi.advanceTimersByTimeAsync(0)

beforeEach(() => {
  vi.useFakeTimers()
  localStorage.clear()
  sent = []
  stops = []
  respond = accept
  vi.stubGlobal('fetch', vi.fn(async (path: string, init: RequestInit) => {
    const s: Sent = { path, ...(JSON.parse(init.body as string) as { userId?: string; items: Item[] }), keepalive: init.keepalive }
    sent.push(s)
    return respond(s)
  }))
  signIn('u1')
})

afterEach(async () => {
  // Empty the outbox, including what is held in memory.
  respond = accept
  vi.restoreAllMocks()
  for (const u of ['u1', 'u2']) {
    const stop = startOutbox(u)
    await settle()
    stop()
  }
  stops.forEach((s) => s())
  signIn(null)
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('playOutbox', () => {
  it('sends a play and a listen at once and forgets them', async () => {
    const onPlaysSent = vi.fn()
    start('u1', { onPlaysSent })
    const id = await queuePlay(play())
    await queueListen(listen)
    await settle()
    expect(sent.map((s) => s.path)).toEqual(['/api/v1/plays/batch', '/api/v1/listens/batch'])
    expect(sent[0].userId).toBe('u1')
    expect(sent[0].items[0]).toMatchObject({ clientId: id, msPlayed: 109000, playedAt: 1_800_000_000 })
    expect(outboxSize('u1')).toBe(0)
    expect(onPlaysSent).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['offline', () => Promise.reject(new TypeError('offline'))],
    ['a server error', () => json({ error: 'x' }, 503)],
    ['signed out', () => json({ error: 'x' }, 401)],
    ['rate limited', () => json({ error: 'x' }, 429)],
    ['a request timeout', () => json({ error: 'x' }, 408)],
    ['a Wi-Fi login page', () => new Response('<html>sign in</html>', { status: 200 })],
    ['an empty answer', () => new Response(null, { status: 204 })],
  ])('keeps a play and retries it under the same id after %s', async (_name, fail) => {
    respond = fail
    start()
    const id = await queuePlay(play())
    await settle()
    expect(outboxSize('u1')).toBe(1)
    respond = accept
    await vi.advanceTimersByTimeAsync(5_000)
    expect(sent).toHaveLength(2)
    expect(sent[1].items[0].clientId).toBe(id)
    expect(outboxSize('u1')).toBe(0)
  })

  it.each([400, 403, 404, 413])('drops reports the server refuses with %i', async (status) => {
    respond = () => json({ error: 'no' }, status)
    const onPlaysRejected = vi.fn()
    start('u1', { onPlaysRejected })
    await queuePlay(play())
    await vi.advanceTimersByTimeAsync(600_000)
    expect(sent).toHaveLength(1)
    expect(outboxSize('u1')).toBe(0)
    expect(onPlaysRejected).toHaveBeenCalledTimes(1)
  })

  it('keeps only the items the server could not handle', async () => {
    respond = () => Promise.reject(new TypeError('offline'))
    await queuePlay(play('ok'))
    await queuePlay(play('bad'))
    await queuePlay(play('later'))
    respond = (s) =>
      json({ results: s.items.map((it, index) => ({ index, status: { ok: 'duplicate', bad: 'rejected', later: 'error' }[it.title] })) })
    start()
    await settle()
    expect(sent).toHaveLength(1)
    respond = accept
    await vi.advanceTimersByTimeAsync(5_000)
    expect(sent[1].items.map((i) => i.title)).toEqual(['later'])
  })

  it('waits longer after each failure, and goes at once when back online', async () => {
    respond = () => Promise.reject(new TypeError('offline'))
    vi.spyOn(Math, 'random').mockReturnValue(1)
    start()
    await queuePlay(play())
    await settle()
    const before = sent.length
    await vi.advanceTimersByTimeAsync(9_000)
    expect(sent.length - before).toBeLessThanOrEqual(1)
    await vi.advanceTimersByTimeAsync(3_600_000)
    const inAnHour = sent.length - before
    expect(inAnHour).toBeGreaterThan(10)
    expect(inAnHour).toBeLessThan(25) // about every 5 minutes in the end
    respond = accept
    window.dispatchEvent(new Event('online'))
    await settle()
    expect(outboxSize('u1')).toBe(0)
  })

  it('sends what an earlier page load left behind', async () => {
    await queuePlay(play()) // nothing is running: it only gets stored
    expect(sent).toHaveLength(0)
    start()
    await settle()
    expect(sent).toHaveLength(1)
    expect(outboxSize('u1')).toBe(0)
  })

  it('never sends one user\'s reports for another', async () => {
    respond = () => Promise.reject(new TypeError('offline'))
    const stop = start('u1')
    const id = await queuePlay(play())
    await settle()
    stop()
    sent = []
    respond = accept
    signIn('u2')
    start('u2')
    // The first user's song is closed out after the switch: still theirs.
    await queuePlayProgress(id, { msPlayed: 200000, completed: true })
    await queuePlay(play('mine'))
    await vi.advanceTimersByTimeAsync(600_000)
    expect(sent.flatMap((s) => s.items.map((i) => i.title))).toEqual(['mine'])
    expect(sent.every((s) => s.userId === 'u2')).toBe(true)
    expect(outboxSize('u1')).toBe(1)
    expect(outboxSize('u2')).toBe(0)
  })

  it('merges the final time into a play that is still waiting', async () => {
    const id = await queuePlay(play())
    await queuePlayProgress(id, { msPlayed: 217000.6, completed: true })
    expect(outboxSize('u1')).toBe(1)
    start()
    await settle()
    expect(sent[0].items).toHaveLength(1)
    expect(sent[0].items[0]).toMatchObject({ clientId: id, msPlayed: 217001, completed: true })
  })

  it('sends the final time under the same id once the play is recorded', async () => {
    start()
    const id = await queuePlay(play())
    await settle()
    await queuePlayProgress(id, { msPlayed: 217000, completed: true })
    await settle()
    expect(sent).toHaveLength(2)
    expect(sent[1].items[0]).toMatchObject({ clientId: id, title: 'Hurt', msPlayed: 217000 })
  })

  it('does not lose a final time that arrives while the play is being sent', async () => {
    let release!: () => void
    respond = async (s) => {
      await new Promise<void>((r) => { release = r })
      return accept(s)
    }
    start()
    const id = await queuePlay(play())
    await queuePlayProgress(id, { msPlayed: 217000, completed: true })
    respond = accept
    release()
    await settle()
    expect(sent.map((s) => s.items[0].msPlayed)).toEqual([109000, 217000])
    expect(outboxSize('u1')).toBe(0)
  })

  it('uses keepalive when the page closes, and keeps the report until it is confirmed', async () => {
    respond = () => Promise.reject(new TypeError('closed'))
    start()
    const id = await queuePlay(play())
    await settle()
    sent = []
    void queuePlayProgress(id, { msPlayed: 150000, completed: false }, true)
    void queueListen(listen, { keepalive: true })
    expect(sent.map((s) => [s.path, s.keepalive])).toEqual([['/api/v1/plays/batch', true], ['/api/v1/listens/batch', true]])
    await settle()
    expect(outboxSize('u1')).toBe(2)
  })

  it('works from memory when storage is blocked or full', async () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('full', 'QuotaExceededError') })
    respond = () => Promise.reject(new TypeError('offline'))
    start()
    await queuePlay(play())
    await settle()
    expect(localStorage.length).toBe(0)
    expect(outboxSize('u1')).toBe(1)
    // It would be gone with the tab, so it gets a keepalive try.
    sent = []
    window.dispatchEvent(new Event('pagehide'))
    expect(sent[0].keepalive).toBe(true)
    respond = accept
    await vi.advanceTimersByTimeAsync(10_000)
    expect(outboxSize('u1')).toBe(0)
  })

  it('is bounded in count and age, and survives corrupt entries', async () => {
    localStorage.setItem('reverb.outbox.v1:u1:play:corrupt0', '{nope')
    await queuePlay(play('first'))
    await vi.advanceTimersByTimeAsync(1000)
    for (let i = 0; i < MAX_ENTRIES; i++) await queuePlay(play(`t${i}`))
    expect(outboxSize('u1')).toBe(MAX_ENTRIES)
    expect(Object.values({ ...localStorage }).some((v) => String(v).includes('"first"'))).toBe(false)
    await vi.advanceTimersByTimeAsync(MAX_AGE_MS + 1)
    expect(outboxSize('u1')).toBe(0)
    expect(localStorage.length).toBe(0)
  })

  it('splits a long backlog into several requests', async () => {
    for (let i = 0; i < 120; i++) await queuePlay(play(`t${i}`))
    start()
    await settle()
    expect(sent.map((s) => s.items.length)).toEqual([50, 50, 20])
  })

  it('gives up on a request that hangs', async () => {
    vi.stubGlobal('fetch', vi.fn((_p: string, init: RequestInit) => new Promise((_, reject) => {
      init.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
    })))
    start()
    await queuePlay(play())
    await vi.advanceTimersByTimeAsync(41_000)
    expect(vi.mocked(fetch).mock.calls.length).toBeGreaterThan(1)
    expect(outboxSize('u1')).toBe(1)
  })

  it('makes one direct attempt when no user is known, storing nothing', async () => {
    signIn(null)
    await queuePlay(play())
    expect(sent).toHaveLength(1)
    expect(sent[0].userId).toBeUndefined()
    expect(localStorage.length).toBe(0)
  })

  it('makes valid ids on plain-http pages, where randomUUID is missing', () => {
    const real = crypto
    for (const c of [real, { getRandomValues: real.getRandomValues.bind(real) }, undefined]) {
      vi.stubGlobal('crypto', c)
      const ids = [newClientId(), newClientId()]
      expect(ids[0]).toMatch(/^[A-Za-z0-9._:-]{8,64}$/)
      expect(ids[0]).not.toBe(ids[1])
    }
  })
})

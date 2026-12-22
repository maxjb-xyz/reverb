import { vi } from 'vitest'
import type { Album, Artist, Track } from '../lib/types'

type Row = Album | Artist | Track

const words = (row: Row) => ('title' in row ? `${row.title} ${row.artist}` : 'artist' in row ? `${row.name} ${row.artist}` : row.name).toLowerCase()

/**
 * Stands in for the server's library lists: pages, the q filter, and sorting
 * by title. The arrays can be changed while a test runs, and so can the
 * answers in other, by path. A number there is an error status.
 */
export function fakeLibrary(rows: { albums?: Album[]; artists?: Artist[]; tracks?: Track[] } = {}) {
  const lib = {
    rows: { albums: [] as Row[], artists: [] as Row[], tracks: [] as Row[], ...rows } as Record<string, Row[]>,
    other: {} as Record<string, unknown>,
    headers: {} as Record<string, string>,
    asked: [] as URL[],
    fetch: vi.fn(async (input: RequestInfo | URL) => {
      const url = new URL(String(input), 'http://localhost')
      lib.asked.push(url)
      const path = url.pathname.replace('/api/v1/library/', '')
      if (path in lib.other) {
        const answer = lib.other[path]
        if (typeof answer === 'number') return new Response('{"error":"no"}', { status: answer })
        return new Response(JSON.stringify(answer), { status: 200 })
      }
      if (!(path in lib.rows)) return new Response('{"error":"not found"}', { status: 404 })
      const p = url.searchParams
      let found = lib.rows[path].filter((r) => words(r).includes((p.get('q') ?? '').toLowerCase()))
      if (p.get('sort') === 'title') found = found.toSorted((a, b) => words(a).localeCompare(words(b)))
      const offset = Number(p.get('offset') ?? 0)
      return new Response(JSON.stringify(found.slice(offset, offset + Number(p.get('limit') ?? 100))), {
        status: 200,
        headers: { 'X-Total-Count': String(found.length), 'X-Library-Source': 'index', ...lib.headers },
      })
    }),
    /** The queries sent for one list, oldest first. */
    queries: (list: string) => lib.asked.filter((u) => u.pathname.endsWith(`/library/${list}`)).map((u) => u.searchParams.toString()),
  }
  vi.stubGlobal('fetch', lib.fetch)
  return lib
}

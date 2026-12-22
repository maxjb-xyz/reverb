// The whole library in pages, sorted and filtered by the server.
import { useQuery, type QueryClient } from '@tanstack/react-query'
import { api, ApiError } from './api'
import type { Album, Artist, Track } from './types'

export type BrowseKind = 'albums' | 'artists' | 'tracks'

interface BrowseRows {
  albums: Album
  artists: Artist
  tracks: Track
}
export type BrowseRow<K extends BrowseKind> = BrowseRows[K]

export type BrowseSort = 'added' | 'title' | 'artist' | 'year' | 'random'

export interface BrowseFilter {
  sort?: BrowseSort
  order?: 'asc' | 'desc'
  q?: string
  genre?: string
  decade?: number
  mood?: string
}

export interface BrowsePage<T> {
  rows: T[]
  /** Length of the whole list; null when the server can't tell. */
  total: number | null
  /** False while the library's own server stands in for Reverb's index. */
  indexed: boolean
}

/** Rows per page. Fills the last grid line at 2, 3, 4, 5 and 6 columns. */
export const PAGE_SIZE = 60

function query(filter: BrowseFilter, limit: number, offset: number): string {
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries(filter)) if (v !== undefined && v !== '') p.set(k, String(v))
  p.set('limit', String(limit))
  if (offset > 0) p.set('offset', String(offset))
  return p.toString()
}

export async function getBrowsePage<K extends BrowseKind>(
  kind: K,
  filter: BrowseFilter,
  offset = 0,
  limit = PAGE_SIZE,
): Promise<BrowsePage<BrowseRow<K>>> {
  const { data, headers } = await api.getWithHeaders<BrowseRow<K>[]>(`/library/${kind}?${query(filter, limit, offset)}`)
  const total = headers.get('X-Total-Count')
  return { rows: data ?? [], total: total === null ? null : Number(total), indexed: headers.get('X-Library-Source') !== 'library' }
}

// Under ['library'], so library changes refresh the pages on screen.
const pageKey = (kind: BrowseKind, filter: BrowseFilter, page: number) => ['library', 'browse', kind, filter, page] as const

export function pageQuery<K extends BrowseKind>(kind: K, filter: BrowseFilter, page: number) {
  return {
    queryKey: pageKey(kind, filter, page),
    queryFn: () => getBrowsePage(kind, filter, page * PAGE_SIZE),
  }
}

/**
 * The first page. While a new sort or filter loads, the rows of the one before
 * it stay up.
 */
export function firstPageQuery<K extends BrowseKind>(kind: K, filter: BrowseFilter) {
  return {
    ...pageQuery(kind, filter, 0),
    placeholderData: (prev: BrowsePage<BrowseRow<K>> | undefined, query?: { queryKey: readonly unknown[] }) =>
      query?.queryKey[2] === kind ? prev : undefined,
  }
}

/** Longest queue started from a song in a list. */
export const MAX_QUEUE = 500

/**
 * The songs to queue when one in a paged list is played: its own page and the
 * loaded pages after it, then as many before it as fit.
 */
export function queueAround(qc: QueryClient, filter: BrowseFilter, page: number, index: number): { tracks: Track[]; start: number } {
  const loaded = (p: number) => qc.getQueryData<BrowsePage<Track>>(pageKey('tracks', filter, p))?.rows
  let tracks = loaded(page) ?? []
  let start = index
  for (let p = page + 1; tracks.length < MAX_QUEUE; p++) {
    const rows = loaded(p)
    if (!rows?.length) break
    tracks = [...tracks, ...rows]
  }
  for (let p = page - 1; p >= 0; p--) {
    const rows = loaded(p)
    if (!rows || tracks.length + rows.length > MAX_QUEUE) break
    tracks = [...rows, ...tracks]
    start += rows.length
  }
  return { tracks: tracks.slice(0, MAX_QUEUE), start }
}

export interface LibraryGenre {
  key: string
  label: string
  tracks: number
  albums: number
  coverArtId: string
}

export interface LibraryDecade {
  decade: number
  tracks: number
  albums: number
  coverArtId: string
}

export interface LibraryMood {
  key: string
  label: string
  description: string
  tracks: number
  coverArtId: string
}

// 503 means the library is still being indexed: ask again now and then until it
// is done.
const groupQuery = {
  refetchInterval: (q: { state: { error: Error | null } }) =>
    q.state.error instanceof ApiError && q.state.error.status === 503 ? 30_000 : (false as const),
}

export function useGenres() {
  return useQuery({
    queryKey: ['library', 'genres'],
    queryFn: () => api.get<{ genres: LibraryGenre[] }>('/library/genres').then((r) => r.genres),
    ...groupQuery,
  })
}

export function useDecades() {
  return useQuery({
    queryKey: ['library', 'decades'],
    queryFn: () => api.get<{ decades: LibraryDecade[] }>('/library/decades').then((r) => r.decades),
    ...groupQuery,
  })
}

export function useMoods() {
  return useQuery({
    queryKey: ['library', 'moods'],
    queryFn: () => api.get<{ moods: LibraryMood[] }>('/library/moods').then((r) => r.moods),
    ...groupQuery,
  })
}

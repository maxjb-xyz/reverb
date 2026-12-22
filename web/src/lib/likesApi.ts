import { useQuery } from '@tanstack/react-query'
import { api } from './api'
import type { ExternalResult, Track } from './types'

export type LikeKind = 'track' | 'album' | 'artist'

/** Names something that can be liked. For an artist, `title` is the name. */
export interface LikeRef {
  kind: LikeKind
  libraryId?: string
  source?: string
  externalId?: string
  title: string
  artist?: string
  album?: string
  isrc?: string
  durationMs?: number
  coverUrl?: string
}

export interface Like extends LikeRef {
  /** Stable identity; survives a change of library server. */
  key: string
  likedAt: number // unix seconds
  coverArtId?: string
  /** The song to play. Missing while it is not in the library. */
  track?: Track
}

export interface LikesPage {
  items: Like[]
  nextCursor: string
  total: number
}

export interface LikeChange {
  kind: LikeKind
  key: string
  liked: boolean
  libraryId?: string
  source?: string
  externalId?: string
}

/** Payload of the `likes.changed` WebSocket frame. */
export interface LikesChangedEvent {
  resync: boolean
  changes: LikeChange[] | null
}

/** The most items one lookup may hold. */
export const MAX_LOOKUP = 500

export const putLike = (ref: LikeRef) => api.put<Like>('/likes', ref)

export function deleteLike(kind: LikeKind, key: string, libraryId?: string) {
  const q = libraryId ? `?libraryId=${encodeURIComponent(libraryId)}` : ''
  return api.del<null>(`/likes/${kind}/${encodeURIComponent(key)}${q}`)
}

export async function lookupLikes(items: (LikeRef & { id: string })[]): Promise<Record<string, string>> {
  const res = await api.post<{ liked: Record<string, string> | null }>('/likes/lookup', { items })
  return res?.liked ?? {}
}

export function getLikes(kind: LikeKind, cursor = '', limit = 200): Promise<LikesPage> {
  const q = new URLSearchParams({ kind, limit: String(limit) })
  if (cursor) q.set('cursor', cursor)
  return api.get<LikesPage>(`/likes?${q}`)
}

/** How many songs the user likes; undefined until known. */
export function useLikedSongCount(): number | undefined {
  return useQuery({ queryKey: ['likes', 'count'], queryFn: () => getLikes('track', '', 1) }).data?.total
}

// Builders for the shapes the app already has.

export function trackLikeRef(t: Track): LikeRef {
  return {
    kind: 'track',
    libraryId: t.id,
    title: t.title,
    artist: t.artist,
    album: t.album,
    durationMs: t.durationMs,
    ...(t.isrc ? { isrc: t.isrc } : {}),
  }
}

/** A song from an online source. It becomes playable once it is downloaded. */
export function externalLikeRef(
  r: Pick<ExternalResult, 'source' | 'externalId' | 'title' | 'artist' | 'album' | 'durationMs' | 'isrc' | 'coverUrl'>,
): LikeRef {
  return {
    kind: 'track',
    source: r.source,
    externalId: r.externalId,
    title: r.title,
    artist: r.artist,
    album: r.album,
    durationMs: r.durationMs,
    ...(r.isrc ? { isrc: r.isrc } : {}),
    ...(r.coverUrl ? { coverUrl: r.coverUrl } : {}),
  }
}

/** An album or artist page: a library id, a source id, or both. */
export function pageLikeRef(
  kind: 'album' | 'artist',
  p: { source: string; id: string; libraryId?: string; name: string; artist?: string; coverUrl?: string },
): LikeRef {
  const libraryId = p.source === 'library' ? p.id : p.libraryId
  return {
    kind,
    title: p.name,
    ...(libraryId ? { libraryId } : {}),
    ...(p.source !== 'library' ? { source: p.source, externalId: p.id } : {}),
    ...(p.artist ? { artist: p.artist } : {}),
    ...(p.coverUrl ? { coverUrl: p.coverUrl } : {}),
  }
}

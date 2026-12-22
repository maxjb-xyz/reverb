import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { api } from './api'

/** An artist the user follows. source + externalId open its page, when set. */
export interface FollowedArtist {
  id: string
  name: string
  source?: string
  externalId?: string
  coverUrl?: string
  coverArtId?: string
  followedAt: number
}

export interface FollowStatus {
  following: boolean
  id?: string
}

export interface FollowPrefs {
  notify: boolean
}

/** A recent release by a followed artist, with how much of it the library has. */
export interface FollowedRelease {
  source: string
  externalId: string
  name: string
  artist: string
  artistId: string
  coverUrl?: string
  kind: 'album' | 'single'
  /** YYYY-MM-DD, or YYYY-MM when the source knows no more. */
  releaseDate: string
  state: 'full' | 'partial' | 'none'
  ownedCount: number
  totalTracks: number
  libraryAlbumId?: string
}

interface FollowingPage {
  artists: FollowedArtist[]
  total: number
}

const PAGE = 60

// Under 'library' so the owned state is asked again when the library changes.
const RELEASES_KEY = ['library', 'following-releases']

const statusKey = (source: string, id: string) => ['following', 'status', source, id]

/** Refetches everything about followed artists. */
export function invalidateFollowing(qc: QueryClient) {
  void qc.invalidateQueries({ queryKey: ['following'] })
  void qc.invalidateQueries({ queryKey: RELEASES_KEY })
}

export function useFollowStatus(source: string, id: string, name: string) {
  const params = new URLSearchParams({ source, externalId: id, name })
  return useQuery({
    queryKey: statusKey(source, id),
    queryFn: () => api.get<FollowStatus>(`/following/status?${params}`),
    enabled: !!source && !!id && !!name,
  })
}

export function useFollow(source: string, id: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.post<FollowedArtist>('/following', { source, externalId: id }),
    onSuccess: (a) => {
      qc.setQueryData<FollowStatus>(statusKey(source, id), { following: true, id: a.id })
      invalidateFollowing(qc)
    },
  })
}

export function useUnfollow() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (artistId: string) => api.del<FollowStatus>(`/following/${encodeURIComponent(artistId)}`),
    onSuccess: (_, artistId) => {
      qc.setQueriesData<FollowStatus>({ queryKey: ['following', 'status'] }, (s) => (s?.id === artistId ? { following: false } : s))
      invalidateFollowing(qc)
    },
  })
}

/** The followed artists, a page at a time. q filters by name. */
export function useFollowing(q: string) {
  return useInfiniteQuery({
    queryKey: ['following', 'list', q],
    queryFn: ({ pageParam }) => api.get<FollowingPage>(`/following?${new URLSearchParams({ q, limit: String(PAGE), offset: String(pageParam) })}`),
    initialPageParam: 0,
    placeholderData: keepPreviousData, // while typing in the filter
    getNextPageParam: (last, pages) => {
      const have = pages.reduce((n, p) => n + p.artists.length, 0)
      return last.artists.length > 0 && have < last.total ? have : undefined
    },
  })
}

export function useFollowedReleases() {
  return useQuery({
    queryKey: RELEASES_KEY,
    queryFn: () => api.get<{ releases: FollowedRelease[] }>('/following/releases').then((r) => r?.releases ?? []),
  })
}

export function useFollowPrefs() {
  return useQuery({ queryKey: ['following', 'prefs'], queryFn: () => api.get<FollowPrefs>('/following/prefs') })
}

export function useSaveFollowPrefs() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (p: FollowPrefs) => api.put<FollowPrefs>('/following/prefs', p),
    onSuccess: (p) => qc.setQueryData(['following', 'prefs'], p),
  })
}

/** "Mar 11" for a full date, "March" when only the month is known. */
export function releaseDateLabel(date: string): string {
  const [y, m, d] = date.split('-').map(Number)
  if (!y || !m) return date
  return d
    ? new Date(y, m - 1, d).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
    : new Date(y, m - 1, 1).toLocaleDateString(undefined, { month: 'long' })
}

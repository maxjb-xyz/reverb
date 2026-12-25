import { useQueries } from '@tanstack/react-query'
import { useState } from 'react'
import { getSongs, type SongPage, type SongSort } from '../../lib/libraryApi'
import { usePlayer } from '../../lib/playerStore'
import { useToastStore } from '../../lib/toastStore'
import { useWindowedRows } from '../../lib/useWindowedRows'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Icon } from '../ui/Icon'
import { Skeleton } from '../ui/Skeleton'
import { TrackRow } from '../ui/TrackRow'

const PAGE = 100
const ROW = 56
/** Songs put in the queue when one is played: some before it, most after. */
const QUEUE_BEFORE = 100
const QUEUE = 500

interface Props {
  query: string
  sort: SongSort
  onError: React.ReactNode
}

/** Every song in the library. Only the part on screen is fetched and drawn. */
export function SongsView({ query, sort, onError }: Props) {
  const playTrackList = usePlayer((s) => s.playTrackList)
  const shuffleAll = usePlayer((s) => s.shuffleAll)
  const current = usePlayer((s) => s.current)
  const playing = usePlayer((s) => s.playing)
  const push = useToastStore((s) => s.push)
  const [total, setTotal] = useState(0)
  const { ref, start, end } = useWindowedRows(total, ROW)
  const base = { q: query, sort, desc: sort === 'added' }

  const firstPage = Math.floor(start / PAGE)
  const lastPage = Math.floor(Math.max(start, end - 1) / PAGE)
  const pages = Array.from({ length: lastPage - firstPage + 1 }, (_, i) => firstPage + i)
  const results = useQueries({
    queries: pages.map((n) => ({
      queryKey: ['library', 'songs', query, sort, n],
      queryFn: () => getSongs({ ...base, offset: n * PAGE, limit: PAGE }),
      staleTime: 60_000,
      // An empty library fills in by itself once the server has read it.
      refetchInterval: (q: { state: { data?: SongPage } }) => (q.state.data?.total === 0 && !query ? 3000 : (false as const)),
    })),
  })
  const head = results.find((r) => r.data)?.data
  // The list's height follows the server's count; adjust while rendering so a
  // new search never shows the old length.
  if (head && head.total !== total) setTotal(head.total)

  if (!head) {
    if (results.some((r) => r.isError)) return onError
    return <div className="space-y-2" data-testid="songs-skeleton">{Array.from({ length: 10 }, (_, i) => <Skeleton key={i} className="h-12 w-full" />)}</div>
  }
  if (head.total === 0) {
    if (head.indexing) return <EmptyState icon="music" title="Reading your library" hint="Your songs show up here in a moment." />
    return query
      ? <EmptyState icon="search" title="No matches" hint={`No song matches "${query}".`} />
      : <EmptyState icon="music" title="No songs yet" hint="Download some music to start building your library." />
  }

  async function playFrom(i: number) {
    try {
      const from = Math.max(0, i - QUEUE_BEFORE)
      const { tracks } = await getSongs({ ...base, offset: from, limit: QUEUE })
      playTrackList(tracks, Math.min(i - from, tracks.length - 1))
    } catch {
      push("Couldn't play that. Check your connection.", 'error')
    }
  }

  async function shuffle() {
    try {
      const { tracks } = await getSongs({ q: query, sort: 'random', limit: QUEUE })
      shuffleAll(tracks)
    } catch {
      push("Couldn't shuffle your songs. Check your connection.", 'error')
    }
  }

  const at = (i: number) => results[Math.floor(i / PAGE) - firstPage]?.data?.tracks[i % PAGE]
  return (
    <div className="space-y-3">
      <div className="flex items-center gap-4">
        <Button variant="primary" onClick={() => void shuffle()} className="gap-2">
          <Icon name="shuffle" className="h-4 w-4" />
          Shuffle
        </Button>
        <span className="text-sm text-text-secondary">
          {head.total.toLocaleString()} {head.total === 1 ? 'song' : 'songs'}
        </span>
      </div>
      <div ref={ref} data-testid="songs-list" className="relative" style={{ height: total * ROW }}>
        <div className="absolute inset-x-0" style={{ transform: `translateY(${start * ROW}px)` }}>
          {Array.from({ length: end - start }, (_, k) => {
            const i = start + k
            const t = at(i)
            const active = !!t && current?.id === t.id
            return (
              <div key={i} className="overflow-hidden" style={{ height: ROW }}>
                {t ? (
                  <TrackRow track={t} index={i} active={active} playing={active ? playing : undefined} onPlay={() => void playFrom(i)} rightWidth="0px" />
                ) : (
                  <Skeleton className="my-1 h-12 w-full" />
                )}
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}

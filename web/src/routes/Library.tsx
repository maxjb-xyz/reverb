import { useEffect, useState } from 'react'
import { PageHeader } from '../components/ui/PageHeader'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { useLibraryStatus } from '../lib/libraryApi'
import { useSyncedPlaylists } from '../lib/syncedPlaylistApi'
import { Chip, MediaCard, Skeleton, EmptyState, Button, Select, Icon } from '../components/ui'
import { LikedSongsEntry } from '../components/LikedSongsEntry'
import { ImportPlaylistDialog } from '../components/ImportPlaylistDialog'
import { AlbumGrid } from '../components/library/AlbumGrid'
import { PagedList } from '../components/library/PagedList'
import { SongList } from '../components/library/SongList'
import { SORTS, sortChoice } from '../lib/browseSort'
import { useDebouncedValue } from '../lib/useDebouncedValue'
import { FollowingView } from '../components/follow/FollowingView'
import { useDocumentTitle } from '../lib/useDocumentTitle'
import { isSharedWithMe, sharedBy } from '../lib/playlistSharing'
import type { SyncedPlaylist } from '../lib/types'

type Filter = 'albums' | 'artists' | 'playlists' | 'songs' | 'following'

// Same order as the library rail, so the two never disagree. The rail has no songs.
const FILTERS: { key: Filter; label: string }[] = [
  { key: 'playlists', label: 'Playlists' },
  { key: 'albums', label: 'Albums' },
  { key: 'artists', label: 'Artists' },
  { key: 'songs', label: 'Songs' },
  { key: 'following', label: 'Following' },
]

/** Shown when the filter box excludes everything (distinct from an empty library). */
function NoMatches({ query }: { query: string }) {
  return <EmptyState icon="search" title="No matches" hint={`Nothing in this view matches "${query}".`} />
}

const SKELETON_COUNT = 10

function SkeletonGrid({ rounded = 'md' }: { rounded?: 'md' | 'full' }) {
  return (
    <div className="rvb-stagger grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5">
      {Array.from({ length: SKELETON_COUNT }).map((_, i) => (
        <div key={i} className="space-y-2 p-3 rounded-lg bg-raised">
          <Skeleton
            className="aspect-square w-full"
            rounded={rounded}
            data-testid="skeleton-cover"
          />
          <Skeleton className="h-3 w-3/4" />
          <Skeleton className="h-2 w-1/2" />
        </div>
      ))}
    </div>
  )
}

/** What a list says when it has no rows: the filter hides them, or there are none. */
function Nothing({ query }: { query: string }) {
  if (query) return <NoMatches query={query} />
  return (
    <EmptyState
      icon="browse"
      title="Nothing here yet"
      hint="Download some music to start building your library."
    />
  )
}

/** Distinct error state for a failed library query — separate from the "empty
 *  library" message so an outage never reads as "you have no music". */
function LibraryError({ onRetry }: { onRetry: () => void }) {
  return (
    <EmptyState
      icon="warn"
      title="Couldn't load your library"
      hint="Something went wrong reaching the server. Check your connection and try again."
      action={
        <Button size="sm" variant="secondary" onClick={onRetry}>
          Retry
        </Button>
      }
    />
  )
}

export default function Library() {
  useDocumentTitle('Library')
  // The view, words and order live in the URL, so the back button returns to
  // the same list.
  const [params, setParams] = useSearchParams()
  const filter = FILTERS.find((f) => f.key === params.get('view'))?.key ?? 'albums'
  const setFilter = (view: Filter) =>
    setParams((p) => {
      p.set('view', view)
      p.delete('sort')
      return p
    }, { replace: true })
  const [importOpen, setImportOpen] = useState(false)
  const navigate = useNavigate()

  const syncedPlaylists = useSyncedPlaylists()
  const libStatus = useLibraryStatus()
  const [query, setQuery] = useState(() => params.get('q') ?? '')
  const words = useDebouncedValue(query.trim(), 250)
  useEffect(() => {
    if ((params.get('q') ?? '') === words) return
    setParams((p) => {
      if (words) p.set('q', words)
      else p.delete('q')
      return p
    }, { replace: true })
  }, [words, params, setParams])

  // Playlists and followed artists have one fixed order.
  const sortable = filter === 'playlists' || filter === 'following' ? null : filter
  const sorts = sortable && SORTS[sortable]
  const sort = sortChoice(sortable ?? 'albums', params.get('sort'))
  const browse = { ...sort.filter, q: words }

  const q = query.trim().toLowerCase()
  const matches = (...fields: (string | undefined)[]) =>
    q === '' || fields.some((f) => f?.toLowerCase().includes(q))

  const playlistList = (syncedPlaylists.data ?? []).filter((pl) => matches(pl.name, sharedBy(pl)))
  const ownPlaylists = playlistList.filter((pl) => !isSharedWithMe(pl))
  const sharedPlaylists = playlistList.filter(isSharedWithMe)

  const playlistGrid = (list: SyncedPlaylist[]) => (
    <div className="rvb-stagger grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5">
      {list.map((pl) => (
        <MediaCard
          key={pl.id}
          title={pl.name}
          subtitle={`${sharedBy(pl) ? `By ${sharedBy(pl)} · ` : ''}${pl.trackCount} track${pl.trackCount !== 1 ? 's' : ''}`}
          coverSrc={pl.coverUrl}
          rounded="md"
          onClick={() => navigate(`/playlist/${pl.id}`)}
        />
      ))}
    </div>
  )

  return (
    <div className="space-y-6">
      {/* Library status banners */}
      {libStatus.data?.state === 'starting' && (
        <div className="rounded-lg border border-border-subtle bg-raised px-4 py-2 text-sm text-text-secondary">
          Library starting… the bundled music server is coming up.
        </div>
      )}
      {libStatus.data?.state === 'degraded' && (
        <div className="rounded-lg border border-error/40 bg-error/10 px-4 py-2 text-sm text-error">
          Library unavailable — the bundled server failed to start. Check logs or switch to an external server in Settings.
        </div>
      )}

      {/* Page header */}
      <PageHeader
        title="Your Library"
        actions={
          <>
          {/* Discographies is a lens on the library (what you're missing), so
              it lives here rather than as a standalone rail entry. */}
          <Button
            size="sm"
            variant="ghost"
            aria-label="Open discographies"
            onClick={() => navigate('/discographies')}
          >
            Discographies
          </Button>
          <Button
            size="sm"
            variant="secondary"
            aria-label="Import from Spotify"
            onClick={() => setImportOpen(true)}
          >
            + Import from Spotify
          </Button>
          </>
        }
      />

      <LikedSongsEntry className="bg-raised hover:bg-raised-hover sm:max-w-sm" />

      {/* View chips, then find-in-view and sort */}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
        <div className="flex gap-2 flex-wrap" role="group" aria-label="Library filter">
          {FILTERS.map(({ key, label }) => (
            <Chip
              key={key}
              selected={filter === key}
              onClick={() => setFilter(key)}
            >
              {label}
            </Chip>
          ))}
        </div>
        <div className="ml-auto flex items-center gap-3">
          <label className="flex h-9 w-44 items-center gap-2 rounded-full bg-input px-3 focus-within:ring-2 focus-within:ring-accent sm:w-56">
            <Icon name="search" className="h-3.5 w-3.5 flex-none text-text-secondary" />
            <input
              type="search"
              aria-label={`Filter ${filter}`}
              placeholder={`Filter ${filter}`}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              className="w-full min-w-0 bg-transparent text-sm text-text-primary outline-none placeholder:text-text-secondary"
            />
          </label>
          {sorts && (
            <Select
              label={`Sort ${filter}`}
              value={sort.value}
              options={sorts}
              onChange={(v) => setParams((p) => { p.set('sort', v); return p }, { replace: true })}
            />
          )}
        </div>
      </div>

      {filter === 'albums' && <AlbumGrid filter={browse} empty={<Nothing query={words} />} />}

      {filter === 'artists' && (
        <PagedList
          kind="artists"
          filter={browse}
          layout="grid"
          remember
          noun={['artist', 'artists']}
          loading={<SkeletonGrid rounded="full" />}
          empty={<Nothing query={words} />}
          render={(ar) => (
            <MediaCard
              key={ar.id}
              title={ar.name}
              coverId={ar.coverArtId || undefined}
              rounded="full"
              onClick={() => navigate(`/artist/library/${encodeURIComponent(ar.id)}`)}
            />
          )}
        />
      )}

      {filter === 'songs' && <SongList filter={browse} empty={<Nothing query={words} />} />}

      {filter === 'following' && <FollowingView query={query} />}

      {/* Playlists grid — the user's own, then those shared with them */}
      {filter === 'playlists' && (
        <>
          {syncedPlaylists.isLoading ? (
            <SkeletonGrid rounded="md" />
          ) : syncedPlaylists.isError ? (
            <LibraryError onRetry={() => void syncedPlaylists.refetch()} />
          ) : (syncedPlaylists.data ?? []).length === 0 ? (
            <EmptyState
              icon="browse"
              title="Nothing here yet"
              hint="Create a playlist or download some music to get started."
            />
          ) : playlistList.length === 0 ? (
            <NoMatches query={query.trim()} />
          ) : (
            <>
              {ownPlaylists.length > 0 && playlistGrid(ownPlaylists)}
              {sharedPlaylists.length > 0 && (
                <section aria-labelledby="library-shared" className="space-y-4">
                  <h2 id="library-shared" className="text-lg font-extrabold tracking-tight text-text-primary">
                    Shared with you
                  </h2>
                  {playlistGrid(sharedPlaylists)}
                </section>
              )}
            </>
          )}
        </>
      )}

      <ImportPlaylistDialog open={importOpen} onClose={() => setImportOpen(false)} />
    </div>
  )
}

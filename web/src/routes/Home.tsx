import { useState, useEffect } from 'react'
import { useNavigate, Link } from 'react-router-dom'
import { useAlbums, coverUrl } from '../lib/libraryApi'
import { useSyncedPlaylists } from '../lib/syncedPlaylistApi'
import { useDownloads } from '../lib/downloadStore'
import { usePlayer } from '../lib/playerStore'
import { api } from '../lib/api'
import * as statsApi from '../lib/statsApi'
import type { RecentRow } from '../lib/statsApi'
import {
  Carousel,
  MediaCard,
  Cover,
  Button,
  Skeleton,
  Equalizer,
  Icon,
} from '../components/ui'
import type { Album, DownloadJob, Track } from '../lib/types'
import { useDocumentTitle } from '../lib/useDocumentTitle'
import { StationsRow } from '../components/radio/StationsRow'
import { MixesRow } from '../components/mixes/MixesRow'
import { NewReleasesRow } from '../components/follow/NewReleasesRow'
import { useAlbumPalette } from '../lib/useAlbumPalette'
import { rgbToCss } from '../lib/palette'

// Synthesize a minimal library Track from a completed download job so it can be
// played. Only valid once the job has a libraryTrackId (i.e. the scan matched the
// downloaded file to a library track). Cover art comes from job.coverArtId.
function trackFromJob(job: DownloadJob): Track {
  return {
    id: job.libraryTrackId ?? '',
    title: job.title ?? '',
    albumId: '',
    album: job.album ?? '',
    artistId: '',
    artist: job.artist ?? '',
    coverArtId: job.coverArtId ?? '',
    trackNumber: 0,
    discNumber: 0,
    durationMs: 0,
    bitRate: 0,
    suffix: '',
    contentType: '',
    isrc: job.isrc,
  }
}

// Synthesize a minimal library Track from a recently-played row so it can be
// played directly. row.CatalogID is a CANONICAL TRACK id (trk_…) — the stream
// boundary resolves canonical ids, so streaming by id works and the cover
// resolves from the same id. (It is NOT an album id; navigating to an album
// route with it would dead-link.)
function trackFromRecent(row: RecentRow): Track {
  return {
    id: row.CatalogID,
    title: row.Title,
    albumId: '',
    album: row.Album,
    artistId: '',
    artist: row.Artist,
    coverArtId: row.CatalogID,
    trackNumber: 0,
    discNumber: 0,
    durationMs: 0,
    bitRate: 0,
    suffix: '',
    contentType: '',
  }
}

// ------------------------------------------------------------------
// ShortcutTile — compact 2-col grid item (56px height)
// ------------------------------------------------------------------
interface ShortcutTileProps {
  title: string
  coverId?: string
  /** Direct image URL (for synced playlists that carry a coverUrl, not a coverArtId). */
  coverSrc?: string
  isPlaying?: boolean
  onClick?: () => void
}

function ShortcutTile({ title, coverId, coverSrc, isPlaying, onClick }: ShortcutTileProps) {
  const src = coverSrc ?? (coverId ? coverUrl(coverId, 56) : undefined)
  return (
    <button
      type="button"
      aria-label={title}
      onClick={onClick}
      className={[
        'group relative flex items-center gap-3 h-14 rounded-md overflow-hidden',
        'bg-white/[.06] hover:bg-white/[.12] text-left',
        'transition-[background-color,transform] duration-200 ease-smooth active:scale-[.98]',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
        isPlaying ? 'text-accent' : 'text-text-primary',
      ].join(' ')}
    >
      {/* Cover art (fixed 56×56 square flush left) */}
      <div className="w-14 h-14 flex-none">
        <Cover src={src} alt={title} size="full" rounded="md" className="w-full h-full" />
      </div>

      {/* Title */}
      <span className="flex-1 truncate text-sm font-bold pr-2">{title}</span>

      {/* Right decoration: Equalizer if playing, else play button on hover */}
      {isPlaying ? (
        <span className="mr-4 flex-none">
          <Equalizer />
        </span>
      ) : (
        <span
          aria-hidden
          className={[
            // Hover-only decoration: below md it would just steal the title's width.
            'mr-3 flex-none w-10 h-10 rounded-full bg-accent',
            'hidden md:inline-grid place-items-center shadow-cover text-surface',
            'opacity-0 translate-y-1.5 group-hover:opacity-100 group-hover:translate-y-0',
            'transition-all duration-300 ease-smooth',
          ].join(' ')}
        >
          <Icon name="play" className="w-4 h-4" />
        </span>
      )}
    </button>
  )
}

// ------------------------------------------------------------------
// SkeletonShortcutTile
// ------------------------------------------------------------------
function SkeletonShortcutTile() {
  return (
    <div className="flex items-center gap-3 h-14 rounded overflow-hidden bg-raised">
      <Skeleton className="w-14 h-14 flex-none rounded-none" />
      <Skeleton className="flex-1 h-4 mr-4" />
    </div>
  )
}

// ------------------------------------------------------------------
// SkeletonCardRow — loading state for a carousel
// ------------------------------------------------------------------
function SkeletonCardRow({ count = 5 }: { count?: number }) {
  return (
    <div className="grid grid-flow-col gap-4 overflow-x-auto pb-2" style={{ gridAutoColumns: '160px' }}>
      {Array.from({ length: count }).map((_, i) => (
        <div key={i} className="p-3 rounded-lg bg-raised">
          <Skeleton className="w-full aspect-square mb-3 rounded-md" />
          <Skeleton className="h-3.5 w-3/4 mb-2" />
          <Skeleton className="h-3 w-1/2" />
        </div>
      ))}
    </div>
  )
}

// ------------------------------------------------------------------
// Main Home component
// ------------------------------------------------------------------
export default function Home() {
  useDocumentTitle('Home')
  const navigate = useNavigate()

  // Real recently-played rows from the stats API
  const [recentPlays, setRecentPlays] = useState<RecentRow[] | null>(null)

  useEffect(() => {
    statsApi.recent(Math.floor(Date.now() / 1000), 20)
      .then((rows) => {
        // De-duplicate consecutive entries with the same CatalogID
        const deduped: RecentRow[] = []
        for (const row of rows) {
          if (deduped.length === 0 || deduped[deduped.length - 1].CatalogID !== row.CatalogID) {
            deduped.push(row)
          }
        }
        setRecentPlays(deduped)
      })
      .catch(() => setRecentPlays([]))
  }, [])

  // Data hooks
  const newestQuery = useAlbums('newest')
  const recentQuery = useAlbums('recent')
  const syncedPlaylistsQuery = useSyncedPlaylists()

  // Completed downloads — newest first
  const allJobs = useDownloads((s) => s.jobs)
  const completedJobs: DownloadJob[] = Object.values(allJobs)
    .filter((j) => j.status === 'completed')
    .sort((a, b) => b.finishedAt - a.finishedAt)

  // Player state — use selectors to avoid re-renders on every scrubber tick
  const current = usePlayer((s) => s.current)
  const playTrackList = usePlayer((s) => s.playTrackList)

  // ------------------------------------------------------------------
  // Derived data
  // ------------------------------------------------------------------
  const isLoading = newestQuery.isLoading || recentQuery.isLoading

  // Shortcut grid: up to 8 items from recent albums + managed playlists combined
  const recentAlbums: Album[] = recentQuery.data ?? []
  const syncedPlaylists = syncedPlaylistsQuery.data ?? []
  const shortcutItems: Array<{ id: string; name: string; coverId?: string; coverSrc?: string; type: 'album' | 'synced-playlist' }> = [
    ...recentAlbums.map((a) => ({ id: a.id, name: a.name, coverId: a.coverArtId, type: 'album' as const })),
    ...syncedPlaylists.map((sp) => ({ id: sp.id, name: sp.name, coverSrc: sp.coverUrl, type: 'synced-playlist' as const })),
  ].slice(0, 8)

  // Hero: first item from newest albums
  const newestAlbums: Album[] = newestQuery.data ?? []
  const heroAlbum = newestAlbums[0] ?? null
  // The top of Home takes a soft wash of the newest album's colour, the same
  // way album pages do, so the landing page is not a flat grey slab.
  const heroPalette = useAlbumPalette(heroAlbum?.coverArtId ? coverUrl(heroAlbum.coverArtId, 200) : undefined)

  // "Jump back in" carousel: use real play history when loaded and non-empty;
  // fall back to library-recent-albums as an approximation.
  // recentPlays===null means the fetch is in-flight; we defer to fallback in that case.
  const hasRealHistory = recentPlays !== null && recentPlays.length > 0
  const jumpBackAlbums = recentAlbums

  // "Recently added": the rest of the newest albums after the hero. This is what
  // fills Home for a library with no listening history yet — without it a full
  // library rendered a single hero and an otherwise blank page.
  const recentlyAdded = newestAlbums.slice(1, 13)

  // First-run / nothing-to-show: no library content and no downloads yet. This is
  // the common state before a library provider is connected or anything is
  // downloaded — guide the user instead of rendering an empty void.
  const jumpBackVisible = hasRealHistory || jumpBackAlbums.length > 0
  const isEmpty =
    !isLoading &&
    shortcutItems.length === 0 &&
    !heroAlbum &&
    !jumpBackVisible &&
    completedJobs.length === 0 &&
    syncedPlaylists.length === 0

  // ------------------------------------------------------------------
  // Handlers
  // ------------------------------------------------------------------
  function handleShortcutClick(item: { id: string; type: 'album' | 'synced-playlist' }) {
    if (item.type === 'album') navigate(`/album/library/${item.id}`)
    else navigate(`/playlist/${item.id}`)
  }

  async function handleHeroPlay() {
    if (!heroAlbum) return
    const full = await api.get<Album>(`/library/album/${heroAlbum.id}`)
    if (full.tracks?.length) playTrackList(full.tracks, 0)
  }

  async function handleAlbumPlay(album: Album) {
    const full = await api.get<Album>(`/library/album/${album.id}`)
    if (full.tracks?.length) playTrackList(full.tracks, 0)
  }

  // ------------------------------------------------------------------
  // Render
  // ------------------------------------------------------------------
  // First-run welcome — replaces the whole feed when there's nothing to show.
  if (isEmpty) {
    return (
      <div className="flex flex-col items-center justify-center gap-6 py-24 text-center">
        <span className="grid h-16 w-16 place-items-center rounded-full bg-raised text-text-secondary">
          <Icon name="browse" className="text-3xl" />
        </span>
        <div className="space-y-2">
          <h1 className="text-2xl font-black tracking-tight text-text-primary">Welcome to Reverb</h1>
          <p className="mx-auto max-w-md text-sm text-text-secondary">
            Search for any song or album to download it into your library — or connect an
            existing music library to browse what you already have.
          </p>
        </div>
        <div className="flex flex-wrap items-center justify-center gap-3">
          <Button variant="primary" onClick={() => navigate('/search')} aria-label="Search music">
            <Icon name="search" className="mr-1.5 h-4 w-4" />
            Search music
          </Button>
          <Button variant="secondary" onClick={() => navigate('/settings/providers')} aria-label="Connect a library">
            Connect a library
          </Button>
        </div>
      </div>
    )
  }

  return (
    <div className="relative">
      <div
        aria-hidden
        data-testid="home-wash"
        className="pointer-events-none absolute -left-4 -right-4 -top-5 h-80 transition-[background] duration-700 sm:-left-6 sm:-right-6 sm:-top-6 lg:-left-8 lg:-right-8"
        style={{
          background: heroPalette
            ? `linear-gradient(to bottom, ${rgbToCss(heroPalette.rgb, 0.38)} 0%, transparent 100%)`
            : 'linear-gradient(to bottom, rgb(var(--color-accent) / .10) 0%, transparent 100%)',
        }}
      />
      <div className="relative">
      {/* Shortcut grid — 2-column, 8 items */}
      {isLoading ? (
        <div className="grid grid-cols-2 gap-2 mb-8" data-testid="shortcut-grid-skeleton">
          {Array.from({ length: 8 }).map((_, i) => (
            <SkeletonShortcutTile key={i} />
          ))}
        </div>
      ) : shortcutItems.length > 0 ? (
        <div className="rvb-stagger grid grid-cols-2 gap-2 mb-8" data-testid="shortcut-grid">
          {shortcutItems.map((item) => {
            const isPlaying = current?.albumId === item.id
            return (
              <ShortcutTile
                key={item.id}
                title={item.name}
                coverId={item.coverId}
                coverSrc={item.coverSrc}
                isPlaying={isPlaying}
                onClick={() => handleShortcutClick(item)}
              />
            )
          })}
        </div>
      ) : null}

      {/* Hero — "Just added to your library" */}
      {!isLoading && heroAlbum && (
        <section className="flex gap-4 items-center mb-10 min-w-0 overflow-hidden sm:gap-6" aria-label="Just added to your library">
          {/* Cover — clickable to open album detail */}
          <Link
            to={`/album/library/${heroAlbum.id}`}
            aria-label={`Open album ${heroAlbum.name}`}
            className={[
              'h-28 w-28 flex-none shadow-cover rounded-md overflow-hidden sm:h-48 sm:w-48',
              'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
            ].join(' ')}
          >
            <Cover
              src={heroAlbum.coverArtId ? coverUrl(heroAlbum.coverArtId, 200) : undefined}
              alt={heroAlbum.name}
              size="full"
              rounded="md"
              className="w-full h-full"
            />
          </Link>

          {/* Info */}
          <div className="min-w-0">
            <p className="flex items-center gap-1.5 text-xs font-bold text-text-secondary mb-2">
              <Icon name="dl" className="w-3.5 h-3.5" />
              Just added to your library
            </p>
            <p className="text-xs font-semibold text-text-secondary mb-1.5">
              Album · {heroAlbum.artist}
            </p>
            {/* Title — also clickable to open album detail */}
            <h1
              className={[
                'text-2xl font-black tracking-tight text-text-primary leading-tight mb-4 line-clamp-2 sm:text-4xl sm:mb-5 sm:line-clamp-1',
              ].join(' ')}
            >
              <Link
                to={`/album/library/${heroAlbum.id}`}
                className={[
                  'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent rounded',
                  'hover:underline',
                ].join(' ')}
              >
                {heroAlbum.name}
              </Link>
            </h1>
            <div className="flex items-center gap-5">
              <Button
                variant="primary"
                size="md"
                aria-label={`Play ${heroAlbum.name}`}
                onClick={handleHeroPlay}
              >
                <Icon name="play" className="w-5 h-5 mr-1" />
                Play
              </Button>
            </div>
          </div>
        </section>
      )}

      {/* Loading hero skeleton */}
      {isLoading && (
        <div className="flex gap-6 items-center mb-10">
          <Skeleton className="w-48 h-48 flex-none" />
          <div className="flex-1 space-y-3">
            <Skeleton className="h-3 w-32" />
            <Skeleton className="h-3 w-24" />
            <Skeleton className="h-8 w-64" />
            <Skeleton className="h-10 w-28 rounded-full" />
          </div>
        </div>
      )}

      {/* "Jump back in" carousel — real play history (with library-recent fallback) */}
      {isLoading ? (
        <section className="mb-8">
          <Skeleton className="h-7 w-36 mb-4" />
          <SkeletonCardRow />
        </section>
      ) : hasRealHistory ? (
        <div className="mb-8">
          <Carousel title="Jump back in">
            {(recentPlays ?? []).map((row, i) => {
              // A recently-PLAYED track plays on click. row.CatalogID is a canonical
              // track id (trk_…), NOT an album id — the stream boundary resolves it,
              // so playing works; an album route would dead-link.
              const play = () => playTrackList([trackFromRecent(row)], 0)
              return (
                <MediaCard
                  key={`${row.CatalogID}-${i}`}
                  title={row.Title}
                  subtitle={row.Artist}
                  coverId={row.CatalogID}
                  onClick={play}
                  onPlay={play}
                />
              )
            })}
          </Carousel>
        </div>
      ) : jumpBackAlbums.length > 0 ? (
        <div className="mb-8">
          <Carousel title="Jump back in">
            {jumpBackAlbums.map((album) => (
              <MediaCard
                key={album.id}
                title={album.name}
                subtitle={album.artist}
                coverId={album.coverArtId}
                onClick={() => navigate(`/album/library/${album.id}`)}
                onPlay={() => handleAlbumPlay(album)}
              />
            ))}
          </Carousel>
        </div>
      ) : null}

      {/* "New releases from artists you follow" — hidden when there are none */}
      {!isLoading && <NewReleasesRow />}

      {/* "Your mixes" — daily mixes from the user's taste, then their own */}
      {!isLoading && <MixesRow />}

      {/* "Radio for you" — stations from the user's taste */}
      {!isLoading && <StationsRow />}

      {/* "Recently added" carousel — newest library albums after the hero */}
      {!isLoading && recentlyAdded.length > 0 && (
        <div className="mb-8">
          <Carousel title="Recently added">
            {recentlyAdded.map((album) => (
              <MediaCard
                key={album.id}
                title={album.name}
                subtitle={album.artist}
                coverId={album.coverArtId}
                onClick={() => navigate(`/album/library/${album.id}`)}
                onPlay={() => handleAlbumPlay(album)}
              />
            ))}
          </Carousel>
        </div>
      )}

      {/* "Recently downloaded" carousel — hidden when no completed downloads */}
      {completedJobs.length > 0 && (
        <div className="mb-8">
          <Carousel title="Recently downloaded">
            {completedJobs.map((job) => {
              // Playable only once the scan has linked the file to a library
              // track; until then it's a non-interactive cover (no fake controls).
              const play = job.libraryTrackId
                ? () => playTrackList([trackFromJob(job)], 0)
                : undefined
              return (
                <MediaCard
                  key={job.id}
                  title={job.title ?? job.album ?? 'Unknown'}
                  subtitle={job.artist}
                  coverId={job.coverArtId || undefined}
                  onClick={play}
                  onPlay={play}
                />
              )
            })}
          </Carousel>
        </div>
      )}
      </div>
    </div>
  )
}

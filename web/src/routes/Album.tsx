import { useState, useEffect, useMemo, useRef, useCallback } from 'react'
import { createPortal } from 'react-dom'
import { Link, useParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { useAlbumDetail } from '../lib/coverageApi'
import { coverUrl } from '../lib/libraryApi'
import { TrackRow } from '../components/ui/TrackRow'
import { QueueMenu } from '../components/QueueMenu'
import { DownloadAction } from '../components/download/DownloadAction'
import { postBatchDownload } from '../lib/downloadApi'
import { postRequest, useRequestStore } from '../lib/requestApi'
import { useToastStore } from '../lib/toastStore'
import { ApiError } from '../lib/api'
import { formatDuration } from '../lib/types'
import type { AlbumDetailTrack, ExternalResult, ExternalTrackRef, Track } from '../lib/types'
import { usePlayer } from '../lib/playerStore'
import { useAuthStore } from '../lib/authStore'
import { Button, IconButton, Cover, Skeleton, EmptyState, Badge, Icon } from '../components/ui'
import { LikeButton } from '../components/LikeButton'
import { externalLikeRef, pageLikeRef } from '../lib/likesApi'
import { useAlbumPalette } from '../lib/useAlbumPalette'
import { useFocusTrap } from '../lib/useFocusTrap'
import { PageHero, StickyHeroBar } from '../components/ui/PageHero'
import * as statsApi from '../lib/statsApi'
import type { EntityStats, PlayCountTrack } from '../lib/statsApi'
import { presetRange, msToHuman } from '../lib/range'
import { useDocumentTitle } from '../lib/useDocumentTitle'

// ── Local helpers ─────────────────────────────────────────────────────────────

/** Build a display Track from an AlbumDetailTrack. When the row is owned, thread the
 *  matched library track's ids through so the artist + album render as clickable links
 *  and the cover resolves; otherwise these fall back to '' (plain text, no link). */
function asTrack(t: AlbumDetailTrack): Track {
  return {
    id: '',
    title: t.title,
    album: t.album ?? '',
    albumId: t.libraryTrack?.albumId ?? '',
    artist: t.artist,
    artistId: t.libraryTrack?.artistId ?? '',
    coverArtId: t.libraryTrack?.coverArtId ?? '',
    trackNumber: t.trackNumber,
    discNumber: 1,
    durationMs: t.durationMs,
    bitRate: 0,
    suffix: '',
    contentType: '',
    ...(t.artistExternalId ? { artistExternalId: t.artistExternalId } : {}),
  }
}

/** Build an ExternalResult from an ExternalTrackRef so DownloadAction can drive it. */
function refToExternalResult(ref: ExternalTrackRef, albumName: string, albumArtist: string): ExternalResult {
  return {
    source: ref.source,
    externalId: ref.externalId,
    title: ref.title,
    artist: ref.artist ?? albumArtist,
    album: ref.album ?? albumName,
    durationMs: ref.durationMs,
    isrc: ref.isrc,
    type: 'track',
  }
}

// ── Component ─────────────────────────────────────────────────────────────────

export default function Album() {
  const { source = 'library', id = '' } = useParams()
  const { data: album, isLoading, isError } = useAlbumDetail(source, id)
  useDocumentTitle(album ? `${album.name} · ${album.artist}` : 'Album')
  const playTrackList = usePlayer((s) => s.playTrackList)
  const toggleShuffle = usePlayer((s) => s.toggleShuffle)
  const shuffle = usePlayer((s) => s.shuffle)
  const currentTrack = usePlayer((s) => s.current)
  const isPlaying = usePlayer((s) => s.playing)
  const palette = useAlbumPalette(album?.coverArtId ? coverUrl(album.coverArtId, 300) : album?.coverUrl)
  const [heroGone, setHeroGone] = useState(false)
  const canRequest = useAuthStore((s) => s.can('request'))
  const canAutoApprove = useAuthStore((s) => s.can('auto_approve'))
  const [bulkSubmitting, setBulkSubmitting] = useState(false)
  const [requestDisclosureOpen, setRequestDisclosureOpen] = useState(false)
  const requestModalRef = useRef<HTMLDivElement>(null)
  const closeRequestModal = useCallback(() => setRequestDisclosureOpen(false), [])
  // Focus trap + Esc + focus restore for the request modal (mirrors ImportPlaylistDialog).
  useFocusTrap(requestDisclosureOpen, requestModalRef, closeRequestModal)

  // ── Listening-history stats ──────────────────────────────────────────────────
  // Hooks must run on every render (before the loading/error early returns), so
  // their inputs are derived defensively from the (possibly undefined) album.

  // Aggregate stat strip — fetched once the album name + artist are known. Album
  // titles collide across artists, so the artist is REQUIRED server-side.
  const [entityStats, setEntityStats] = useState<EntityStats | null>(null)
  const albumName = album?.name
  const albumArtistName = album?.artist
  useEffect(() => {
    if (!albumName || !albumArtistName) return
    statsApi
      .entity('album', albumName, presetRange('all'), albumArtistName)
      .then(setEntityStats)
      .catch(() => setEntityStats(null))
  }, [albumName, albumArtistName])

  // Per-track play counts — keyed on the owned tracks' library ids so the
  // "Played N×" caption can render. Lookup-only (never-played → 0).
  const playCountTracks = useMemo<PlayCountTrack[]>(
    () =>
      (album?.tracks ?? [])
        .filter((t) => t.state === 'full' && t.libraryTrack)
        .map((t) => ({
          key: t.libraryTrack!.id,
          title: t.title,
          artist: t.artist,
          album: t.album ?? album?.name ?? '',
          durationMs: t.durationMs,
          ...(t.libraryTrack!.isrc ? { isrc: t.libraryTrack!.isrc } : {}),
        })),
    [album?.tracks, album?.name],
  )
  const playCountKeys = playCountTracks.map((t) => t.key).join(',')
  const { data: playCounts } = useQuery({
    queryKey: ['album-play-counts', source, id, playCountKeys],
    queryFn: () => statsApi.playCounts(playCountTracks),
    enabled: playCountTracks.length > 0,
  })

  if (isLoading) {
    return (
      <div data-testid="album-skeleton" className="space-y-6">
        {/* Header skeleton */}
        <header className="flex items-end gap-6 pt-4">
          <Skeleton className="h-52 w-52 flex-none" rounded="md" />
          <div className="flex-1 space-y-3 pb-2">
            <Skeleton className="h-3 w-12" />
            <Skeleton className="h-10 w-64" />
            <Skeleton className="h-3 w-48" />
            <Skeleton className="h-10 w-28 rounded-full" rounded="md" />
          </div>
        </header>
        {/* Track row skeletons */}
        <div className="space-y-1">
          {Array.from({ length: 8 }).map((_, i) => (
            <Skeleton key={i} className="h-14 w-full" rounded="md" />
          ))}
        </div>
      </div>
    )
  }

  if (isError || !album) {
    return (
      <EmptyState
        icon="browse"
        title="Album not found"
        hint="This album may have been removed from your library."
      />
    )
  }

  // ── Derived data ────────────────────────────────────────────────────────────

  // Owned tracks in order — used for Play/Shuffle and ownedIndexOf
  const ownedTracks: Track[] = album.tracks
    .filter((t) => t.state === 'full' && t.libraryTrack)
    .map((t) => ({ ...t.libraryTrack!, ...(t.artistExternalId ? { artistExternalId: t.artistExternalId } : {}) }))

  // Missing externalRefs for batch download
  const missingRefs: ExternalTrackRef[] = album.tracks
    .filter((t) => t.state === 'none' && t.externalRef)
    .map((t) => t.externalRef!)

  const hasMissing = album.ownedCount < album.totalCount

  // Map from libraryTrack id → index within ownedTracks (for per-row onPlay)
  const ownedIndexMap = new Map<string, number>(
    ownedTracks.map((t, i) => [t.id, i]),
  )

  // Cover source: prefer coverArtId proxy, fall back to direct coverUrl
  const coverSrc = album.coverArtId ? coverUrl(album.coverArtId, 300) : album.coverUrl

  // Album artist: the album-level artist field (may differ from track-level artists)
  const albumArtist = album.artist

  // Total duration: sum across all tracks (owned + missing)
  const totalDurationMs = album.tracks.reduce((acc, t) => acc + t.durationMs, 0)

  return (
    <div className="space-y-6">
      {/* Subtle gradient wash behind header */}
      <PageHero rgb={palette?.rgb} onVisibleChange={(v) => setHeroGone(!v)}>
        <header className="relative z-10 flex items-end gap-4 pt-2 sm:gap-6">
          {/* Sized wrapper: the cover shrinks on phones so the title keeps its room. */}
          <div className="h-28 w-28 flex-none sm:h-52 sm:w-52">
            <Cover src={coverSrc} alt={album.name} size="full" rounded="md" className="shadow-cover" />
          </div>
          <div className="min-w-0 pb-1">
            <div className="text-xs font-semibold uppercase tracking-widest text-text-muted mb-1">
              Album
            </div>
            <h1 className="text-2xl font-black leading-tight tracking-tight text-text-primary line-clamp-3 sm:text-4xl sm:line-clamp-1">
              {album.name}
            </h1>
            <div className="mt-2 text-sm text-text-secondary flex flex-wrap items-center gap-x-1">
              {album.artistId ? (
                <Link
                  to={`/artist/library/${album.artistId}`}
                  className="font-semibold text-text-primary hover:text-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent rounded"
                >
                  {album.artist}
                </Link>
              ) : (
                <span className="font-semibold text-text-primary">{album.artist}</span>
              )}
              {album.year ? <span>· {album.year}</span> : null}
              {album.totalCount ? <span>· {album.totalCount} songs</span> : null}
              {totalDurationMs > 0 ? <span>· {formatDuration(totalDurationMs)}</span> : null}
              {hasMissing ? (
                <span className="text-accent">· {album.ownedCount} of {album.totalCount} in library</span>
              ) : null}
            </div>

            {/* Listening-history stat strip — hidden when Plays === 0 / no history */}
            {entityStats !== null && entityStats.Plays > 0 && (
              <p
                className="mt-1 text-xs text-text-secondary flex flex-wrap items-center gap-x-1"
                data-testid="album-stat-strip"
              >
                <span>{entityStats.Plays} plays</span>
                <span className="text-text-muted">·</span>
                <span>{msToHuman(entityStats.MsPlayed)} listened</span>
                {entityStats.FirstPlayed > 0 && (
                  <>
                    <span className="text-text-muted">·</span>
                    <span>since {new Date(entityStats.FirstPlayed * 1000).getFullYear()}</span>
                  </>
                )}
              </p>
            )}

            <div className="mt-4 flex items-center gap-3">
              <Button
                variant="primary"
                size="md"
                disabled={ownedTracks.length === 0}
                onClick={() => ownedTracks.length && playTrackList(ownedTracks, 0)}
                aria-label={`Play ${album.name}`}
              >
                <Icon name="play" className="w-5 h-5 mr-1" />
                Play
              </Button>
              <IconButton
                name="shuffle"
                label={`Shuffle ${album.name}`}
                onClick={() => {
                  if (!ownedTracks.length) return
                  if (!shuffle) toggleShuffle()
                  playTrackList(ownedTracks, 0)
                }}
                disabled={ownedTracks.length === 0}
              />
              <LikeButton
                size="md"
                item={pageLikeRef('album', { source: album.source, id: album.id, libraryId: album.libraryAlbumId, name: album.name, artist: album.artist, coverUrl: album.coverUrl })}
              />
              <QueueMenu name={album.name} tracks={ownedTracks} />
              {/* Acquisition action — ONE capability-gated, mutually-exclusive
                  button. auto_approve → "Download missing" (direct); else request
                  → "Request album" (pending); else neither. A user with both caps
                  sees only Download (the auto_approve branch wins). */}
              {canAutoApprove && hasMissing && (
                <Button
                  variant="secondary"
                  size="md"
                  disabled={bulkSubmitting}
                  onClick={() => {
                    setBulkSubmitting(true)
                    void postBatchDownload(missingRefs).finally(() => setBulkSubmitting(false))
                  }}
                  aria-label={`Download missing · ${missingRefs.length}`}
                >
                  {bulkSubmitting ? 'Starting downloads…' : `Download missing · ${missingRefs.length}`}
                </Button>
              )}
              {!canAutoApprove && canRequest && (
                <Button
                  variant="secondary"
                  size="md"
                  aria-label="Request album"
                  onClick={() => setRequestDisclosureOpen(true)}
                >
                  Request album
                </Button>
              )}
            </div>
          </div>
        </header>
      </PageHero>
      <StickyHeroBar visible={heroGone} title={album.name} rgb={palette?.rgb} onPlay={() => ownedTracks.length && playTrackList(ownedTracks, 0)} playDisabled={ownedTracks.length === 0} playLabel={`Play ${album.name}`} />

      {/* Request album disclosure modal */}
      {requestDisclosureOpen &&
        createPortal(
          <>
            <div
              className="fixed inset-0 z-40"
              aria-hidden="true"
              onClick={() => setRequestDisclosureOpen(false)}
            />
            <div
              ref={requestModalRef}
              role="dialog"
              aria-modal="true"
              aria-label="Request album"
              className="animate-fade-in fixed left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 z-50 w-80 max-w-[calc(100vw-2rem)] rounded-xl border border-border-subtle bg-raised p-4 shadow-pop"
              onClick={(e) => e.stopPropagation()}
            >
              <p className="text-sm font-bold text-text-primary">Request the whole album?</p>
              <p className="mt-1 text-xs text-text-secondary">
                This fetches the full album via the album downloader
                {album.name ? ` — "${album.name}"` : ''}.
              </p>
              <div className="mt-3 flex justify-end gap-2">
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label="Cancel"
                  onClick={() => setRequestDisclosureOpen(false)}
                >
                  Cancel
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  aria-label="Confirm request album"
                  onClick={() => {
                    setRequestDisclosureOpen(false)
                    postRequest({
                      kind: 'album',
                      source,
                      externalId: id,
                      title: album.name,
                      artist: albumArtist,
                      album: album.name,
                      coverArtId: album.coverArtId,
                      coverUrl: album.coverUrl,
                      trackCount: album.totalCount,
                    })
                      .then((req) => useRequestStore.getState().upsert(req))
                      .catch((err) => {
                        console.error('[Album] postRequest failed:', err)
                        if (err instanceof ApiError && err.status === 429 && typeof err.body?.error === 'string') {
                          useToastStore.getState().push(err.body.error, 'error')
                        } else {
                          useToastStore.getState().push("Couldn't file your request", 'error')
                        }
                      })
                  }}
                >
                  Confirm
                </Button>
              </div>
            </div>
          </>,
          document.body,
        )}

      {/* Track list */}
      <div className="rvb-stagger space-y-0.5">
        {album.tracks.map((t, i) => {
          if (t.state === 'full' && t.libraryTrack) {
            const ownedIdx = ownedIndexMap.get(t.libraryTrack.id) ?? 0
            const isActive = currentTrack?.id === t.libraryTrack.id
            const playCount = playCounts?.[t.libraryTrack.id] ?? 0
            return (
              <TrackRow
                key={t.libraryTrack.id}
                track={t.libraryTrack}
                index={i}
                active={isActive}
                playing={isActive ? isPlaying : undefined}
                onPlay={() => playTrackList(ownedTracks, ownedIdx)}
                coverSrc={t.libraryTrack.coverArtId ? undefined : t.coverUrl}
                artistTo={t.artistExternalId ? `/artist/spotify/${t.artistExternalId}` : undefined}
                albumTo={t.albumExternalId ? `/album/spotify/${t.albumExternalId}` : undefined}
                caption={playCount > 0 ? `Played ${playCount}×` : undefined}
                variant="album"
                // Only mark owned rows when some of the album is missing —
                // on a fully owned album the label is noise on every row.
                right={
                  hasMissing ? (
                    <Badge kind="in-library">
                      <Icon name="check" className="text-xs" />
                      In Library
                    </Badge>
                  ) : undefined
                }
                rightWidth={hasMissing ? '120px' : '0px'}
              />
            )
          }

          // Fallback: any other state (none, partial, pending, or unexpected) renders a
          // non-playable row so no track ever silently vanishes from the list.
          const displayTrack = asTrack(t)
          const right = t.externalRef
            ? (
              <DownloadAction
                result={refToExternalResult(t.externalRef, album.name, album.artist)}
                onPlay={(libraryTrackId) => playTrackList([{ ...asTrack(t), id: libraryTrackId }], 0)}
              />
            )
            : undefined
          return (
            <TrackRow
              key={t.libraryTrack?.id ?? t.externalRef?.externalId ?? i}
              track={displayTrack}
              likeRef={t.externalRef ? externalLikeRef(refToExternalResult(t.externalRef, album.name, album.artist)) : undefined}
              index={i}
              onPlay={() => {}}
              coverSrc={t.coverUrl ?? album.coverUrl}
              variant="album"
              right={right}
              rightWidth={right ? '120px' : undefined}
            />
          )
        })}
        {album.tracks.length === 0 && (
          <EmptyState icon="browse" title="No tracks in this album" />
        )}
      </div>
    </div>
  )
}

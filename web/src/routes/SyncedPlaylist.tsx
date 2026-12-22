import { useCallback, useEffect, useRef, useState } from 'react'
import { useParams, useNavigate, useLocation, Link } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import {
  useSyncedPlaylist,
  syncNow,
  downloadMissingForPlaylist,
  updateSyncSettings,
  deleteSyncedPlaylist,
  renameSyncedPlaylist,
  removeSyncedTrack,
  uploadPlaylistCover,
  reorderSyncedTracks,
  copyPlaylist,
  leavePlaylist,
} from '../lib/syncedPlaylistApi'
import type { TrackOrderEntry } from '../lib/syncedPlaylistApi'
import { TrackRow } from '../components/ui/TrackRow'
import { DownloadAction } from '../components/download/DownloadAction'
import { Button, IconButton, Cover, Skeleton, EmptyState, Badge, Toggle, Select, Icon, ConfirmDialog } from '../components/ui'
import { PortalMenu } from '../components/PortalMenu'
import { MenuItem } from '../components/MenuItem'
import { MoveHandle } from '../components/playlist/MoveHandle'
import { SharePlaylistDialog } from '../components/playlist/SharePlaylistDialog'
import { QueueMenuItems } from '../components/QueueMenu'
import type { ExternalResult, ExternalTrackRef, AlbumDetailTrack, Track } from '../lib/types'
import { externalLikeRef } from '../lib/likesApi'
import { sharedBy } from '../lib/playlistSharing'
import { usePlayer } from '../lib/playerStore'
import { useAuthStore } from '../lib/authStore'
import { useToastStore } from '../lib/toastStore'
import { useAlbumPalette } from '../lib/useAlbumPalette'
import { PageHero, StickyHeroBar } from '../components/ui/PageHero'

// ── Local helpers ─────────────────────────────────────────────────────────────

/** Relative human-readable time from a unix timestamp (seconds). */
function relativeTime(unixSeconds: number): string {
  if (!unixSeconds) return 'Never synced'
  const diffSec = Math.floor(Date.now() / 1000) - unixSeconds
  if (diffSec < 60) return 'just now'
  const diffMin = Math.floor(diffSec / 60)
  if (diffMin < 60) return `${diffMin}m ago`
  const diffHr = Math.floor(diffMin / 60)
  if (diffHr < 24) return `${diffHr}h ago`
  const diffDays = Math.floor(diffHr / 24)
  return `${diffDays}d ago`
}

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
function refToExternalResult(ref: ExternalTrackRef, playlistName: string): ExternalResult {
  return {
    source: ref.source,
    externalId: ref.externalId,
    title: ref.title,
    artist: ref.artist ?? '',
    album: ref.album ?? playlistName,
    durationMs: ref.durationMs,
    isrc: ref.isrc,
    type: 'track',
  }
}

const INTERVAL_OPTIONS = [
  { value: '0', label: 'Manual' },
  { value: '86400', label: 'Daily' },
  { value: '604800', label: 'Weekly' },
]

// ── Component ─────────────────────────────────────────────────────────────────

export default function SyncedPlaylist() {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { data: detail, isLoading, isError } = useSyncedPlaylist(id)
  const playTrackList = usePlayer((s) => s.playTrackList)
  const currentTrack = usePlayer((s) => s.current)
  const isPlaying = usePlayer((s) => s.playing)
  // "Download all missing" is a direct download — gated on auto_approve. There is
  // no bulk-request path here; a user without auto_approve sees no bulk-download
  // button (per-item DownloadAction on missing rows is unaffected).
  const canAutoApprove = useAuthStore((s) => s.can('auto_approve'))
  const canCreatePlaylists = useAuthStore((s) => s.can('can_create_playlists'))
  const [bulkSubmitting, setBulkSubmitting] = useState(false)

  // "…" menu state
  const [menuOpen, setMenuOpen] = useState(false)
  const [confirmRemoveOpen, setConfirmRemoveOpen] = useState(false)
  const [confirmLeaveOpen, setConfirmLeaveOpen] = useState(false)
  const [shareOpen, setShareOpen] = useState(false)
  const menuTriggerRef = useRef<HTMLDivElement>(null)

  const closeShare = useCallback(() => setShareOpen(false), [])

  // Inline title edit state
  const [editingName, setEditingName] = useState(false)
  const [nameInput, setNameInput] = useState('')
  const nameInputRef = useRef<HTMLInputElement>(null)
  // A playlist that was just created opens with its title ready to type over,
  // so nobody ends up with a row of playlists all called "New playlist".
  const location = useLocation()
  const openRenaming = (location.state as { rename?: boolean } | null)?.rename === true
  const detailName = detail?.name
  // Adjusted during render (not in an effect) so the editor is open on first paint.
  const [renameArmed, setRenameArmed] = useState(openRenaming)
  if (renameArmed && detailName !== undefined) {
    setRenameArmed(false)
    setNameInput(detailName)
    setEditingName(true)
  }
  useEffect(() => {
    // Drop the flag so a reload or Back does not reopen the editor.
    if (openRenaming) navigate(location.pathname, { replace: true, state: null })
  }, [openRenaming, navigate, location.pathname])
  // Set synchronously by Escape so the blur-triggered handleRename can tell a
  // cancel from a save (React state wouldn't flush before the blur fires).
  const renameCancelledRef = useRef(false)

  // Schedule settings local state — seeded from detail once loaded
  const [syncEnabled, setSyncEnabled] = useState<boolean | null>(null)
  const [intervalSec, setIntervalSec] = useState<number | null>(null)
  const [autoDownload, setAutoDownload] = useState<boolean | null>(null)

  // Cover upload state
  const coverInputRef = useRef<HTMLInputElement>(null)
  const [coverUploading, setCoverUploading] = useState(false)
  const [coverError, setCoverError] = useState<string | null>(null)

  // Drag-reorder state: optimistic local ordering of track indices
  // It holds positions in one song list, so it is void once that list changes,
  // by our own save or by someone else's edit.
  const [reordered, setReordered] = useState<{ list: AlbumDetailTrack[]; order: number[] } | null>(null)
  const trackOrder = reordered && reordered.list === detail?.tracks ? reordered.order : null
  const dragSourceIdx = useRef<number | null>(null)
  useEffect(() => {
    dragSourceIdx.current = null
  }, [detail?.tracks])

  // Seed local state from detail once it loads / changes
  useEffect(() => {
    if (!detail) return
    /* eslint-disable react-hooks/set-state-in-effect -- intentional: seed local form state when server record loads */
    setSyncEnabled(detail.syncEnabled)
    setIntervalSec(detail.syncIntervalSec)
    setAutoDownload(detail.autoDownload)
    /* eslint-enable react-hooks/set-state-in-effect */
    // eslint-disable-next-line react-hooks/exhaustive-deps -- intentional: re-seed when the playlist or its settings change, not on every detail refresh
  }, [detail?.id, detail?.syncEnabled, detail?.syncIntervalSec, detail?.autoDownload])

  const palette = useAlbumPalette(detail?.coverUrl)
  const [heroGone, setHeroGone] = useState(false)

  // ── Loading / error states ──────────────────────────────────────────────────

  if (isLoading) {
    return (
      <div data-testid="synced-playlist-skeleton" className="space-y-6">
        <header className="flex items-end gap-6 pt-4">
          <Skeleton className="h-52 w-52 flex-none" rounded="md" />
          <div className="flex-1 space-y-3 pb-2">
            <Skeleton className="h-3 w-24" />
            <Skeleton className="h-10 w-64" />
            <Skeleton className="h-3 w-48" />
            <Skeleton className="h-10 w-28 rounded-full" rounded="md" />
          </div>
        </header>
        <div className="space-y-1">
          {Array.from({ length: 8 }).map((_, i) => (
            <Skeleton key={i} className="h-14 w-full" rounded="md" />
          ))}
        </div>
      </div>
    )
  }

  if (isError || !detail) {
    return (
      <EmptyState
        icon="browse"
        title="Playlist not found"
        hint="It may have been removed, or it isn't shared with you anymore."
      />
    )
  }

  // ── Derived data ────────────────────────────────────────────────────────────

  const tracks = detail.tracks ?? []

  // Servers from before sharing don't send these: the playlist is the user's own.
  const canManage = detail.canManage !== false
  const canEditSongs = detail.mode === 'once' && detail.canEdit !== false
  const owner = sharedBy(detail)
  const shared = detail.visibility !== undefined && detail.visibility !== 'private'
  // Leaving changes nothing for a viewer of a playlist everyone can see.
  const canLeave = detail.role === 'collaborator' || (detail.role === 'viewer' && detail.visibility === 'people')
  const addedBy = (t: AlbumDetailTrack) => (shared && t.addedBy ? `Added by ${t.addedBy.username}` : undefined)

  const ownedTracks: Track[] = tracks
    .filter((t) => t.state === 'full' && t.libraryTrack)
    .map((t) => ({ ...t.libraryTrack!, ...(t.artistExternalId ? { artistExternalId: t.artistExternalId } : {}) }))

  const missingCount = tracks.filter((t) => t.state === 'none').length

  const ownedIndexMap = new Map<string, number>(
    ownedTracks.map((t, i) => [t.id, i]),
  )

  // Resolved local settings (fall back to detail values)
  const effectiveSyncEnabled = syncEnabled ?? detail.syncEnabled
  const effectiveIntervalSec = intervalSec ?? detail.syncIntervalSec
  const effectiveAutoDownload = autoDownload ?? detail.autoDownload

  // ── Mutation helpers ────────────────────────────────────────────────────────

  async function handleSyncNow() {
    try {
      await syncNow(id)
      qc.invalidateQueries({ queryKey: ['synced-playlist', id] })
    } catch (err) {
      console.error('Sync failed:', err)
      useToastStore.getState().push("Couldn't sync this playlist", 'error')
    }
  }

  async function handleDownloadMissing() {
    if (bulkSubmitting) return
    setBulkSubmitting(true)
    try {
      await downloadMissingForPlaylist(id)
    } catch (err) {
      console.error('Download missing failed:', err)
      useToastStore.getState().push("Couldn't start downloading missing tracks", 'error')
    } finally {
      setBulkSubmitting(false)
    }
  }

  async function handleUpdateSettings(patch: { syncEnabled?: boolean; intervalSec?: number; autoDownload?: boolean }) {
    const next = {
      syncEnabled: patch.syncEnabled ?? effectiveSyncEnabled,
      intervalSec: patch.intervalSec ?? effectiveIntervalSec,
      autoDownload: patch.autoDownload ?? effectiveAutoDownload,
    }
    try {
      await updateSyncSettings(id, next)
      qc.invalidateQueries({ queryKey: ['synced-playlist', id] })
    } catch (err) {
      console.error('Failed to update sync settings:', err)
      useToastStore.getState().push("Couldn't save sync settings", 'error')
    }
  }

  async function handleRename() {
    setEditingName(false)
    if (renameCancelledRef.current) {
      renameCancelledRef.current = false
      return
    }
    const trimmed = nameInput.trim()
    if (!trimmed || trimmed === detail?.name) return
    try {
      await renameSyncedPlaylist(id, trimmed)
      void qc.invalidateQueries({ queryKey: ['synced-playlist', id] })
      void qc.invalidateQueries({ queryKey: ['synced-playlists'] })
    } catch {
      // silent — title will revert on next render
    }
  }

  function handleDelete() {
    setMenuOpen(false)
    setConfirmRemoveOpen(true)
  }

  async function confirmDelete() {
    setConfirmRemoveOpen(false)
    try {
      await deleteSyncedPlaylist(id)
      qc.invalidateQueries({ queryKey: ['synced-playlists'] })
      navigate('/library')
    } catch (err) {
      console.error('Failed to delete synced playlist:', err)
      useToastStore.getState().push("Couldn't remove this playlist", 'error')
    }
  }

  async function handleCopy() {
    setMenuOpen(false)
    try {
      const copy = await copyPlaylist(id)
      void qc.invalidateQueries({ queryKey: ['synced-playlists'] })
      navigate(`/playlist/${copy.id}`)
      useToastStore.getState().push('Copied to your playlists', 'success')
    } catch (err) {
      console.error('Failed to copy playlist:', err)
      useToastStore.getState().push("Couldn't copy this playlist", 'error')
    }
  }

  async function confirmLeave() {
    setConfirmLeaveOpen(false)
    try {
      await leavePlaylist(id)
      void qc.invalidateQueries({ queryKey: ['synced-playlists'] })
      navigate('/library')
    } catch (err) {
      console.error('Failed to leave playlist:', err)
      useToastStore.getState().push("Couldn't leave this playlist", 'error')
    }
  }

  async function handleRemoveTrack(source: string, externalId: string) {
    try {
      await removeSyncedTrack(id, source, externalId)
      qc.invalidateQueries({ queryKey: ['synced-playlist', id] })
    } catch (err) {
      console.error('Failed to remove track:', err)
      useToastStore.getState().push("Couldn't remove that track", 'error')
    }
  }

  async function handleCoverFileChange(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    if (!file) return
    setCoverError(null)
    setCoverUploading(true)
    try {
      await uploadPlaylistCover(id, file)
      qc.invalidateQueries({ queryKey: ['synced-playlist', id] })
    } catch {
      setCoverError("Couldn't upload — try a smaller image")
    } finally {
      setCoverUploading(false)
      // Reset so the same file can be re-selected
      if (coverInputRef.current) coverInputRef.current.value = ''
    }
  }

  // Build the track order payload from current (possibly reordered) tracks
  function buildTrackOrderPayload(orderedTracks: AlbumDetailTrack[]): TrackOrderEntry[] {
    return orderedTracks
      .filter((t) => t.key)
      .map((t) => ({ source: t.key!.source, externalId: t.key!.externalId }))
  }

  function handleDragStart(idx: number) {
    dragSourceIdx.current = idx
  }

  function handleDragOver(e: React.DragEvent<HTMLDivElement>, idx: number) {
    e.preventDefault()
    const from = dragSourceIdx.current
    if (from === null || from === idx || from >= tracks.length || !detail) return
    const currentOrder = trackOrder ?? tracks.map((_, i) => i)
    const next = [...currentOrder]
    const [moved] = next.splice(from, 1)
    next.splice(idx, 0, moved)
    dragSourceIdx.current = idx
    setReordered({ list: detail.tracks, order: next })
  }

  async function handleDrop(e: React.DragEvent<HTMLDivElement>) {
    e.preventDefault()
    dragSourceIdx.current = null
    if (trackOrder) await saveOrder(trackOrder)
  }

  /** Moves the song at a position in the shown order one place up or down. */
  function moveTrack(idx: number, by: 1 | -1) {
    if (!detail) return
    const next = [...(trackOrder ?? tracks.map((_, i) => i))]
    const [moved] = next.splice(idx, 1)
    next.splice(idx + by, 0, moved)
    setReordered({ list: detail.tracks, order: next })
    void saveOrder(next)
  }

  async function saveOrder(positions: number[]) {
    const orderedTracks = positions.map((i) => tracks[i])
    const order = buildTrackOrderPayload(orderedTracks)
    try {
      await reorderSyncedTracks(id, order)
      qc.invalidateQueries({ queryKey: ['synced-playlist', id] })
    } catch (err) {
      console.error('Failed to reorder tracks:', err)
      useToastStore.getState().push("Couldn't save the new track order", 'error')
      // Restore server order on failure
      setReordered(null)
      qc.invalidateQueries({ queryKey: ['synced-playlist', id] })
    }
  }

  function handleDragEnd() {
    dragSourceIdx.current = null
  }

  // ── Render ──────────────────────────────────────────────────────────────────

  return (
    <div className="space-y-6">
      {/* Gradient wash header */}
      <PageHero rgb={palette?.rgb} onVisibleChange={(v) => setHeroGone(!v)}>
        <header className="relative z-10 flex items-end gap-4 pt-2 sm:gap-6">
          {/* Cover — interactive (change-cover) for the owner, with mode='once' */}
          <div className="relative h-28 w-28 flex-none group/cover sm:h-52 sm:w-52">
            <Cover
              src={detail.coverUrl}
              alt={detail.name}
              size="full"
              rounded="md"
              className="shadow-cover"
            />
            {detail.mode === 'once' && canManage && (
              <>
                <button
                  type="button"
                  aria-label="Change cover"
                  disabled={coverUploading}
                  onClick={() => coverInputRef.current?.click()}
                  className="absolute inset-0 flex flex-col items-center justify-center gap-1 rounded-md bg-black/0 group-hover/cover:bg-black/50 transition-colors opacity-0 group-hover/cover:opacity-100 focus-visible:opacity-100 focus-visible:bg-black/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent text-white cursor-pointer disabled:cursor-wait"
                >
                  <Icon name="camera" className="text-2xl" />
                  <span className="text-xs font-semibold">
                    {coverUploading ? 'Uploading…' : 'Change cover'}
                  </span>
                </button>
                <input
                  ref={coverInputRef}
                  type="file"
                  accept="image/png,image/jpeg,image/webp"
                  className="sr-only"
                  aria-label="Upload cover image"
                  onChange={(e) => void handleCoverFileChange(e)}
                  data-testid="cover-file-input"
                />
              </>
            )}
          </div>
          {coverError && (
            <p role="alert" className="absolute bottom-2 left-0 right-0 text-center text-xs text-error">
              {coverError}
            </p>
          )}
          <div className="min-w-0 pb-1">
            <div className="flex items-center gap-2 mb-1">
              <span className="text-xs font-semibold uppercase tracking-widest text-text-muted">
                {detail.source === 'spotify' && detail.mode === 'synced' ? 'Synced playlist' : 'Playlist'}
              </span>
              {detail.source === 'spotify' && (
                <Badge kind="status" tone="success">
                  {detail.source}
                </Badge>
              )}
            </div>
            {editingName && canManage ? (
              <input
                ref={nameInputRef}
                value={nameInput}
                aria-label="Playlist name"
                className="text-3xl sm:text-4xl font-black leading-tight tracking-tight text-text-primary bg-transparent border-b border-text-primary outline-none w-full truncate"
                onChange={(e) => setNameInput(e.target.value)}
                onBlur={() => void handleRename()}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') { e.currentTarget.blur() }
                  if (e.key === 'Escape') { renameCancelledRef.current = true; e.currentTarget.blur() }
                }}
                onFocus={(e) => e.currentTarget.select()}
                autoFocus
              />
            ) : (
              <h1
                className={[
                  'text-3xl sm:text-4xl font-black leading-tight tracking-tight text-text-primary truncate',
                  canManage ? 'cursor-pointer hover:opacity-80 transition-opacity' : '',
                ].join(' ')}
                onClick={
                  canManage
                    ? () => {
                      setNameInput(detail.name)
                      setEditingName(true)
                    }
                    : undefined
                }
                title={canManage ? 'Click to rename' : undefined}
              >
                {detail.name}
              </h1>
            )}
            <div className="mt-2 text-sm text-text-secondary flex flex-wrap items-center gap-x-1">
              {owner && <span>By {owner} ·</span>}
              <span>
                {detail.source === 'local'
                  ? `${detail.totalCount} song${detail.totalCount !== 1 ? 's' : ''}`
                  : `${detail.ownedCount} of ${detail.totalCount} in library`}
              </span>
              {detail.source !== 'local' && missingCount > 0 && (
                <span className="text-accent">· {missingCount} missing</span>
              )}
              {shared && (
                <span>· {detail.visibility === 'everyone' ? 'Shared with everyone' : owner ? 'Shared with you' : 'Shared with people'}</span>
              )}
            </div>
            {detail.source === 'spotify' && detail.mode === 'synced' && (
              <div className="mt-1 text-xs text-text-muted">
                Synced {relativeTime(detail.lastSyncedAt)}
              </div>
            )}
            <div className="mt-4 flex items-center gap-3 flex-wrap">
              <Button
                variant="primary"
                size="md"
                disabled={ownedTracks.length === 0}
                onClick={() => ownedTracks.length && playTrackList(ownedTracks, 0)}
                aria-label={`Play ${detail.name}`}
              >
                <Icon name="play" className="w-5 h-5 mr-1" />
                Play
              </Button>
              {canAutoApprove && (!shared || canCreatePlaylists) && missingCount > 0 && (
                <Button
                  variant="secondary"
                  size="md"
                  disabled={bulkSubmitting}
                  onClick={() => void handleDownloadMissing()}
                  aria-label={`Download all missing · ${missingCount}`}
                >
                  {bulkSubmitting ? 'Starting downloads…' : `Download all missing · ${missingCount}`}
                </Button>
              )}
              {detail.mode !== 'once' && canManage && (
                <Button
                  variant="secondary"
                  size="md"
                  onClick={() => void handleSyncNow()}
                  aria-label="Sync now"
                >
                  Sync now
                </Button>
              )}
              {/* "…" overflow menu — rendered via portal to escape scroll-container clip */}
              <div ref={menuTriggerRef} className="inline-flex">
                <IconButton
                  name="down"
                  label="More options"
                  onClick={() => setMenuOpen((o) => !o)}
                  aria-label="More options"
                />
              </div>
              {menuOpen && (
                <PortalMenu
                  triggerRef={menuTriggerRef}
                  onClose={() => setMenuOpen(false)}
                  label="Synced playlist options"
                  widthClass="w-72"
                  keyboard
                >
                  <div className="border-b border-border-subtle p-1">
                    <QueueMenuItems tracks={ownedTracks} onDone={() => setMenuOpen(false)} />
                  </div>
                  {(detail.canManage || canCreatePlaylists || canLeave) && (
                    <div className="border-b border-border-subtle p-1">
                      {detail.canManage && (
                        <MenuItem onSelect={() => { setMenuOpen(false); setShareOpen(true) }}>Share</MenuItem>
                      )}
                      {canCreatePlaylists && (
                        <MenuItem onSelect={() => void handleCopy()}>Make a copy</MenuItem>
                      )}
                      {canLeave && (
                        <MenuItem onSelect={() => { setMenuOpen(false); setConfirmLeaveOpen(true) }}>Leave playlist</MenuItem>
                      )}
                    </div>
                  )}
                  {/* Schedule settings panel — hidden for one-time imports */}
                  {detail.mode !== 'once' && canManage && (
                    <div className="px-4 py-3 space-y-3 border-b border-border-subtle">
                      <p className="text-xs font-semibold uppercase tracking-widest text-text-muted">
                        Schedule
                      </p>
                      <div className="flex items-center justify-between gap-3">
                        <span className="text-sm text-text-primary">Auto-sync</span>
                        <Toggle
                          checked={effectiveSyncEnabled}
                          label="Auto-sync"
                          onChange={(v) => {
                            setSyncEnabled(v)
                            void handleUpdateSettings({ syncEnabled: v })
                          }}
                        />
                      </div>
                      <div className="flex items-center justify-between gap-3">
                        <span className="text-sm text-text-primary">Interval</span>
                        <Select
                          value={String(effectiveIntervalSec)}
                          options={INTERVAL_OPTIONS}
                          label="Sync interval"
                          onChange={(v) => {
                            const sec = Number(v)
                            setIntervalSec(sec)
                            void handleUpdateSettings({ intervalSec: sec })
                          }}
                        />
                      </div>
                      {/* Turning it on needs auto_approve. */}
                      {(canAutoApprove || effectiveAutoDownload) && (
                        <div className="flex items-center justify-between gap-3">
                          <span className="text-sm text-text-primary">Auto-download missing</span>
                          <Toggle
                            checked={effectiveAutoDownload}
                            label="Auto-download missing"
                            onChange={(v) => {
                              setAutoDownload(v)
                              void handleUpdateSettings({ autoDownload: v })
                            }}
                          />
                        </div>
                      )}
                    </div>
                  )}
                  {canManage && (
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => void handleDelete()}
                      className="flex w-full items-center gap-3 rounded-b-xl px-4 py-2.5 text-sm text-text-primary hover:bg-raised-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                    >
                      Remove
                    </button>
                  )}
                </PortalMenu>
              )}
            </div>
          </div>
        </header>
      </PageHero>
      <StickyHeroBar visible={heroGone} title={detail.name} rgb={palette?.rgb} onPlay={() => ownedTracks.length && playTrackList(ownedTracks, 0)} playDisabled={ownedTracks.length === 0} playLabel={`Play ${detail.name}`} />

      {/* Track list */}
      <div className="rvb-stagger space-y-0.5">
        {(trackOrder ?? tracks.map((_, i) => i)).map((origIdx, displayIdx) => {
          const t = tracks[origIdx]
          const isDraggable = canEditSongs

          const dragHandle = isDraggable
            ? (
              <MoveHandle
                title={t.title}
                onUp={displayIdx > 0 ? () => moveTrack(displayIdx, -1) : undefined}
                onDown={displayIdx < tracks.length - 1 ? () => moveTrack(displayIdx, 1) : undefined}
              />
            )
            : undefined

          const dragProps = isDraggable
            ? {
              draggable: true,
              onDragStart: () => handleDragStart(displayIdx),
              onDragOver: (e: React.DragEvent<HTMLDivElement>) => handleDragOver(e, displayIdx),
              onDrop: (e: React.DragEvent<HTMLDivElement>) => void handleDrop(e),
              onDragEnd: handleDragEnd,
            }
            : {}

          if (t.state === 'full' && t.libraryTrack) {
            const ownedIdx = ownedIndexMap.get(t.libraryTrack.id) ?? 0
            const isActive = currentTrack?.id === t.libraryTrack.id
            return (
              <div key={t.libraryTrack.id} className="flex items-center group" {...dragProps}>
                {dragHandle}
                <div className="flex-1 min-w-0">
                  <TrackRow
                    track={t.libraryTrack}
                    index={origIdx}
                    active={isActive}
                    playing={isActive ? isPlaying : undefined}
                    onPlay={() => playTrackList(ownedTracks, ownedIdx)}
                    coverSrc={t.libraryTrack?.coverArtId ? undefined : t.coverUrl}
                    artistTo={t.artistExternalId ? `/artist/spotify/${t.artistExternalId}` : undefined}
                    albumTo={t.albumExternalId ? `/album/spotify/${t.albumExternalId}` : undefined}
                    right={
                      <div className="flex items-center gap-1 group">
                        {canEditSongs && t.key && (
                          <button
                            type="button"
                            aria-label={`Remove ${t.title} from playlist`}
                            className="md:opacity-0 md:group-hover:opacity-100 transition-opacity rounded p-1 text-text-muted hover:text-text-primary focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                            onClick={(e) => { e.stopPropagation(); void handleRemoveTrack(t.key!.source, t.key!.externalId) }}
                          >
                            <Icon name="x" className="text-xs" />
                          </button>
                        )}
                        <Badge kind="in-library">
                          <Icon name="check" className="text-xs" />
                          <span className="sr-only sm:not-sr-only">In Library</span>
                        </Badge>
                      </div>
                    }
                    rightWidth={canEditSongs ? '156px' : '120px'}
                    caption={addedBy(t)}
                  />
                </div>
              </div>
            )
          }

          // Non-owned tracks: display row with DownloadAction right slot
          const displayTrack = asTrack(t)
          const missingArtistTo = t.artistExternalId ? `/artist/spotify/${t.artistExternalId}` : undefined
          const missingAlbumTo = t.albumExternalId ? `/album/spotify/${t.albumExternalId}` : undefined
          const missingArtistNode = missingArtistTo
            ? (
              <Link
                to={missingArtistTo}
                onClick={(e) => e.stopPropagation()}
                onDoubleClick={(e) => e.stopPropagation()}
                className="hover:underline focus-visible:outline-none focus-visible:underline"
              >
                {t.artist}
              </Link>
            )
            : undefined
          const missingAlbumNode = missingAlbumTo
            ? (
              <Link
                to={missingAlbumTo}
                onClick={(e) => e.stopPropagation()}
                onDoubleClick={(e) => e.stopPropagation()}
                className="hover:underline focus-visible:outline-none focus-visible:underline"
              >
                {t.album ?? ''}
              </Link>
            )
            : undefined
          const downloadAction = t.externalRef
            ? (
              <DownloadAction
                result={refToExternalResult(t.externalRef, detail.name)}
                onPlay={(libraryTrackId) => playTrackList([{ ...asTrack(t), id: libraryTrackId }], 0)}
              />
            )
            : undefined
          const right = (t.key || downloadAction)
            ? (
              <div className="flex items-center gap-1 group">
                {canEditSongs && t.key && (
                  <button
                    type="button"
                    aria-label={`Remove ${t.title} from playlist`}
                    className="md:opacity-0 md:group-hover:opacity-100 transition-opacity rounded p-1 text-text-muted hover:text-text-primary focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                    onClick={(e) => { e.stopPropagation(); void handleRemoveTrack(t.key!.source, t.key!.externalId) }}
                  >
                    <Icon name="x" className="text-xs" />
                  </button>
                )}
                {downloadAction}
              </div>
            )
            : undefined
          return (
            <div key={t.libraryTrack?.id ?? t.key?.externalId ?? origIdx} className="flex items-center group" {...dragProps}>
              {dragHandle}
              <div className="flex-1 min-w-0">
                <TrackRow
                  track={displayTrack}
                  index={origIdx}
                  onPlay={() => {}}
                  coverSrc={t.coverUrl ?? detail.coverUrl}
                  likeRef={
                    t.externalRef
                      ? externalLikeRef({ ...refToExternalResult(t.externalRef, t.album ?? ''), artist: t.externalRef.artist || t.artist, coverUrl: t.coverUrl })
                      : undefined
                  }
                  artistNode={missingArtistNode}
                  albumNode={missingAlbumNode}
                  right={right}
                  rightWidth={right ? (canEditSongs ? '156px' : '120px') : undefined}
                  caption={addedBy(t)}
                />
              </div>
            </div>
          )
        })}
        {tracks.length === 0 && (
          <EmptyState icon="browse" title="No tracks in this playlist" />
        )}
      </div>
      <ConfirmDialog
        open={confirmRemoveOpen}
        title={`Remove "${detail.name}"?`}
        body={
          shared
            ? 'The playlist is removed for everyone it is shared with. Music already in the library stays.'
            : 'The playlist is removed from Reverb. Music already in your library stays.'
        }
        confirmLabel="Remove"
        onCancel={() => setConfirmRemoveOpen(false)}
        onConfirm={() => void confirmDelete()}
      />
      <ConfirmDialog
        open={confirmLeaveOpen}
        title={`Leave "${detail.name}"?`}
        body={
          detail.visibility === 'everyone'
            ? "You can still listen to it, but you can't edit it anymore. Songs you added stay."
            : 'It disappears from your library until its owner shares it with you again. Songs you added stay.'
        }
        confirmLabel="Leave"
        onCancel={() => setConfirmLeaveOpen(false)}
        onConfirm={() => void confirmLeave()}
      />
      {shareOpen && detail.canManage && <SharePlaylistDialog playlist={detail} onClose={closeShare} />}
    </div>
  )
}

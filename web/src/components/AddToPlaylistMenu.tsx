import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { Icon } from './ui'
import { createPlaylist } from '../lib/libraryApi'
import { useSyncedPlaylists, addSyncedTrack } from '../lib/syncedPlaylistApi'
import type { SyncedTrackEntry } from '../lib/syncedPlaylistApi'
import type { Track } from '../lib/types'

interface AddToPlaylistMenuProps {
  /** One song… */
  track?: Track
  /** …or several, added in order. */
  tracks?: Track[]
  onClose: () => void
}

const FOCUSABLE = 'button, [href], input, [tabindex]:not([tabindex="-1"])'

/**
 * AddToPlaylistMenu — small popover that adds the given songs to one of the
 * user's managed playlists, or to a freshly created one. Mirrors the
 * focus-trap / Esc / backdrop pattern of DownloadPopover.
 */
export function AddToPlaylistMenu({ track, tracks, onClose }: AddToPlaylistMenuProps) {
  const songs = tracks ?? (track ? [track] : [])
  const panelRef = useRef<HTMLDivElement>(null)
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { data: playlists, isLoading } = useSyncedPlaylists()

  const [newName, setNewName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  // Focus trap + Esc close (mirrors DownloadPopover).
  useEffect(() => {
    const previouslyFocused = document.activeElement as HTMLElement | null
    const panel = panelRef.current
    if (panel) {
      const focusable = Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE))
      focusable[0]?.focus()
    }

    function handleKey(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        onClose()
        return
      }
      if (e.key === 'Tab' && panelRef.current) {
        const focusable = Array.from(
          panelRef.current.querySelectorAll<HTMLElement>(FOCUSABLE),
        ).filter((el) => !el.hasAttribute('disabled'))
        if (focusable.length === 0) return
        const first = focusable[0]
        const last = focusable[focusable.length - 1]
        if (e.shiftKey) {
          if (document.activeElement === first) {
            e.preventDefault()
            last.focus()
          }
        } else if (document.activeElement === last) {
          e.preventDefault()
          first.focus()
        }
      }
    }

    document.addEventListener('keydown', handleKey)
    return () => {
      document.removeEventListener('keydown', handleKey)
      previouslyFocused?.focus()
    }
  }, [onClose])

  function buildEntry(track: Track): SyncedTrackEntry {
    return {
      source: 'library',
      externalId: track.id,
      title: track.title,
      artist: track.artist,
      album: track.album,
      isrc: track.isrc,
      durationMs: track.durationMs,
      coverArtId: track.coverArtId || undefined,
    }
  }

  async function addAll(playlistId: string) {
    // One at a time: the playlist keeps the order they are added in.
    for (const t of songs) await addSyncedTrack(playlistId, buildEntry(t))
  }

  function done(playlistId?: string) {
    qc.invalidateQueries({ queryKey: ['synced-playlists'] })
    if (playlistId) {
      qc.invalidateQueries({ queryKey: ['synced-playlist', playlistId] })
    }
    onClose()
  }

  async function addToExisting(id: string) {
    if (busy) return
    setBusy(true)
    setError(null)
    try {
      await addAll(id)
      done(id)
    } catch {
      setError('Could not add to playlist.')
      setBusy(false)
    }
  }

  async function createAndAdd() {
    const name = newName.trim()
    if (!name || busy) return
    setBusy(true)
    setError(null)
    try {
      const pl = await createPlaylist(name)
      await addAll(pl.id)
      done(pl.id)
      navigate(`/playlist/${pl.id}`)
    } catch {
      setError('Could not create playlist.')
      setBusy(false)
    }
  }

  return createPortal(
    <>
      {/* Backdrop — click closes */}
      <div
        data-testid="add-to-playlist-backdrop"
        className="fixed inset-0 z-[62]"
        aria-hidden="true"
        onClick={onClose}
      />

      {/* Modal panel — centered via fixed positioning */}
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-label="Add to playlist"
        className="animate-fade-in fixed left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 z-[63] w-80 max-w-[calc(100vw-2rem)] rounded-xl border border-border-subtle bg-raised shadow-pop"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="px-3 pb-1 pt-3">
          <p className="text-sm font-bold text-text-primary">Add to playlist</p>
        </div>

        {/* New playlist — inline input */}
        <div className="px-3 pb-2 pt-1">
          <div className="flex items-center gap-2">
            <input
              type="text"
              value={newName}
              placeholder="New playlist"
              aria-label="New playlist name"
              disabled={busy}
              onChange={(e) => setNewName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  void createAndAdd()
                }
              }}
              className="min-w-0 flex-1 rounded-lg border border-border-subtle bg-surface px-2.5 py-1.5 text-sm text-text-primary placeholder:text-text-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
            />
            <button
              type="button"
              aria-label="Create playlist and add"
              disabled={busy || newName.trim() === ''}
              onClick={() => void createAndAdd()}
              className="inline-grid h-8 w-8 flex-none place-items-center rounded-lg bg-accent text-on-accent transition-opacity hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent disabled:cursor-not-allowed disabled:opacity-40"
            >
              <Icon name="plus" className="text-base" />
            </button>
          </div>
        </div>

        {/* Existing managed playlists */}
        <ul className="max-h-60 overflow-y-auto p-1.5 pt-0" role="list">
          {isLoading && (
            <li className="px-2.5 py-2 text-xs text-text-muted">Loading playlists…</li>
          )}
          {!isLoading && (playlists?.length ?? 0) === 0 && (
            <li className="px-2.5 py-2 text-xs text-text-muted">
              No playlists yet — name one above to start.
            </li>
          )}
          {playlists?.map((pl) => (
            <li key={pl.id}>
              <button
                type="button"
                aria-label={`Add to ${pl.name}`}
                disabled={busy}
                onClick={() => void addToExisting(pl.id)}
                className="flex w-full items-center gap-3 rounded-lg px-2.5 py-2 text-left transition-colors hover:bg-raised-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent active:opacity-80 disabled:cursor-not-allowed disabled:opacity-40"
              >
                <span className="flex h-8 w-8 flex-none items-center justify-center rounded-lg bg-surface text-accent">
                  <Icon name="music" className="text-base" />
                </span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-semibold text-text-primary">
                    {pl.name}
                  </span>
                  <span className="block text-xs text-text-muted">
                    {pl.trackCount} {pl.trackCount === 1 ? 'track' : 'tracks'}
                  </span>
                </span>
              </button>
            </li>
          ))}
        </ul>

        {error && (
          <p className="px-3 pb-3 text-xs text-text-muted" role="alert">
            {error}
          </p>
        )}
      </div>
    </>,
    document.body,
  )
}

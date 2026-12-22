import { useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useQueryClient } from '@tanstack/react-query'
import { Button, IconButton, Select, Skeleton, Toggle } from '../ui'
import { usePeople, usePlaylistSharing, updatePlaylistSharing } from '../../lib/syncedPlaylistApi'
import type { PersonRef, PlaylistMemberRole, PlaylistSharing, SyncedPlaylist } from '../../lib/types'

const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled])'

const ROLES: { value: PlaylistMemberRole; label: string }[] = [
  { value: 'viewer', label: 'Can listen' },
  { value: 'collaborator', label: 'Can edit' },
]

interface SharePlaylistDialogProps {
  playlist: SyncedPlaylist
  onClose: () => void
}

/** Choose who else can see a playlist. Mount it to open it. */
export function SharePlaylistDialog({ playlist, onClose }: SharePlaylistDialogProps) {
  const titleId = useId()
  const panelRef = useRef<HTMLDivElement>(null)
  const qc = useQueryClient()
  const sharing = usePlaylistSharing(playlist.id)
  const people = usePeople()

  // Null until something is changed, so the form follows the server until then.
  const [draft, setDraft] = useState<PlaylistSharing | null>(null)
  const [search, setSearch] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  // Focus trap and Esc, like the other dialogs.
  useEffect(() => {
    const previouslyFocused = document.activeElement as HTMLElement | null
    panelRef.current?.querySelector<HTMLElement>(FOCUSABLE)?.focus()

    function handleKey(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        onClose()
        return
      }
      if (e.key !== 'Tab' || !panelRef.current) return
      const focusable = Array.from(panelRef.current.querySelectorAll<HTMLElement>(FOCUSABLE))
      if (focusable.length === 0) return
      const first = focusable[0]
      const last = focusable[focusable.length - 1]
      const outside = !panelRef.current.contains(document.activeElement)
      if (e.shiftKey && (outside || document.activeElement === first)) {
        e.preventDefault()
        last.focus()
      } else if (!e.shiftKey && (outside || document.activeElement === last)) {
        e.preventDefault()
        first.focus()
      }
    }

    document.addEventListener('keydown', handleKey)
    return () => {
      document.removeEventListener('keydown', handleKey)
      previouslyFocused?.focus()
    }
  }, [onClose])

  const value = draft ?? sharing.data
  // The songs of a synced playlist come from its source, so nobody can edit them.
  const followsSource = playlist.mode !== undefined && playlist.mode !== 'once'

  function change(patch: Partial<PlaylistSharing>) {
    if (!value) return
    setError(null)
    setDraft({ ...value, ...patch })
  }

  function add(person: PersonRef) {
    if (!value) return
    change({ members: [...value.members, { ...person, role: 'viewer' }] })
    setSearch('')
    // The button that was pressed is gone now.
    panelRef.current?.querySelector<HTMLElement>('input[type="search"]')?.focus()
  }

  async function save() {
    if (!draft || saving) return
    setSaving(true)
    setError(null)
    try {
      const saved = await updatePlaylistSharing(playlist.id, draft)
      qc.setQueryData(['playlist-sharing', playlist.id], saved)
      void qc.invalidateQueries({ queryKey: ['synced-playlist', playlist.id] })
      void qc.invalidateQueries({ queryKey: ['synced-playlists'] })
      onClose()
    } catch {
      setError("Couldn't save. Someone on the list may have left the server.")
      setSaving(false)
    }
  }

  const q = search.trim().toLowerCase()
  const candidates = (people.data ?? []).filter(
    (p) =>
      p.id !== playlist.ownerId &&
      !value?.members.some((m) => m.id === p.id) &&
      p.username.toLowerCase().includes(q),
  )

  return createPortal(
    <>
      <div className="fixed inset-0 z-40 bg-canvas/80 backdrop-blur-sm animate-fade-in" aria-hidden="true" onClick={onClose} />
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="pointer-events-none fixed inset-0 z-50 flex items-center justify-center p-4"
      >
        <div
          ref={panelRef}
          className="pointer-events-auto flex max-h-full w-full max-w-md flex-col gap-5 overflow-y-auto rounded-xl border border-border-subtle bg-raised p-6 shadow-pop animate-scale-in"
        >
          <h2 id={titleId} className="text-lg font-extrabold tracking-tight text-text-primary">
            Share "{playlist.name}"
          </h2>

          {sharing.isError ? (
            <div className="space-y-3">
              <p role="alert" className="text-sm text-text-secondary">Couldn't load who this is shared with.</p>
              <Button size="sm" onClick={() => void sharing.refetch()}>Retry</Button>
            </div>
          ) : !value ? (
            <div className="space-y-3" data-testid="share-skeleton">
              <Skeleton className="h-6 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : (
            <>
              <div className="flex items-center justify-between gap-4">
                <div>
                  <p className="text-sm font-semibold text-text-primary">Everyone on this server</p>
                  <p className="text-xs text-text-secondary">Can listen and make their own copy</p>
                </div>
                <Toggle
                  checked={value.everyone}
                  label="Share with everyone on this server"
                  onChange={(everyone) => change({ everyone })}
                />
              </div>

              <div className="space-y-2">
                <p className="text-sm font-semibold text-text-primary">People</p>
                {followsSource && (
                  <p className="text-xs text-text-secondary">
                    This playlist follows its source, so people can listen but not edit.
                  </p>
                )}
                {value.members.length > 0 && (
                  <ul className="space-y-1" aria-label="Shared with">
                    {value.members.map((m) => (
                      <li key={m.id} className="flex items-center gap-2">
                        <span className="min-w-0 flex-1 truncate text-sm text-text-primary">{m.username}</span>
                        {!followsSource && (
                          <Select
                            value={m.role}
                            options={ROLES}
                            label={`What ${m.username} can do`}
                            onChange={(role) =>
                              change({
                                members: value.members.map((x) =>
                                  x.id === m.id ? { ...x, role: role as PlaylistMemberRole } : x,
                                ),
                              })
                            }
                          />
                        )}
                        <IconButton
                          name="x"
                          size="sm"
                          label={`Stop sharing with ${m.username}`}
                          onClick={() => change({ members: value.members.filter((x) => x.id !== m.id) })}
                        />
                      </li>
                    ))}
                  </ul>
                )}
                {people.isError ? (
                  <div className="flex items-center justify-between gap-3">
                    <p role="alert" className="text-xs text-text-secondary">Couldn't load people.</p>
                    <Button size="sm" onClick={() => void people.refetch()}>Retry</Button>
                  </div>
                ) : people.isLoading ? (
                  <Skeleton className="h-10 w-full" />
                ) : (people.data ?? []).length === 0 ? (
                  <p className="text-xs text-text-secondary">Nobody else has an account on this server yet.</p>
                ) : (
                  <>
                    <input
                      type="search"
                      value={search}
                      onChange={(e) => setSearch(e.target.value)}
                      placeholder="Add people"
                      aria-label="Find people to add"
                      className="w-full rounded-lg border border-border-subtle bg-surface px-3 py-2 text-sm text-text-primary placeholder:text-text-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                    />
                    {candidates.length > 0 ? (
                      <ul className="max-h-40 overflow-y-auto" aria-label="People to add">
                        {candidates.map((p) => (
                          <li key={p.id}>
                            <button
                              type="button"
                              onClick={() => add(p)}
                              aria-label={`Add ${p.username}`}
                              className="flex w-full items-center justify-between gap-3 rounded-lg px-3 py-2 text-left text-sm text-text-primary hover:bg-raised-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent"
                            >
                              <span className="truncate">{p.username}</span>
                              <span className="flex-none text-xs font-semibold text-accent">Add</span>
                            </button>
                          </li>
                        ))}
                      </ul>
                    ) : (
                      q !== '' && <p className="px-3 text-xs text-text-secondary">Nobody to add by that name.</p>
                    )}
                  </>
                )}
              </div>
            </>
          )}

          {error && <p role="alert" className="text-sm text-error">{error}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={onClose}>Cancel</Button>
            <Button variant="primary" disabled={!draft || saving} onClick={() => void save()}>
              {saving ? 'Saving…' : 'Save'}
            </Button>
          </div>
        </div>
      </div>
    </>,
    document.body,
  )
}

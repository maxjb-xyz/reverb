import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useNavigate } from 'react-router-dom'
import { trackCoverUrl } from '../lib/libraryApi'
import { useIsLiked, useLikes } from '../lib/likesStore'
import { usePlayer } from '../lib/playerStore'
import { useToastStore } from '../lib/toastStore'
import { useTrackMenu, type TrackMenuItem, type TrackMenuRequest } from '../lib/trackMenuStore'
import { useUI } from '../lib/uiStore'
import type { Track } from '../lib/types'
import { AddToPlaylistMenu } from './AddToPlaylistMenu'
import { useStartRadio } from './radio/useStartRadio'
import { Cover } from './ui/Cover'
import { Icon } from './ui/Icon'

const WIDTH = 240

/** Draws the song menu wherever openTrackMenu was called: at the pointer on a computer, a sheet on a phone. */
export function TrackMenuHost() {
  const req = useTrackMenu((s) => s.open)
  const close = useTrackMenu((s) => s.close)
  const [adding, setAdding] = useState<Track[] | null>(null)
  return (
    <>
      {req && <Menu key={`${req.x},${req.y},${req.tracks[0].id}`} req={req} onClose={close} onAdd={setAdding} />}
      {adding && <AddToPlaylistMenu tracks={adding} onClose={() => setAdding(null)} />}
    </>
  )
}

function Menu({ req, onClose, onAdd }: { req: TrackMenuRequest; onClose(): void; onAdd(t: Track[]): void }) {
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  const navigate = useNavigate()
  const { start: startRadio } = useStartRadio()
  const playNext = usePlayer((s) => s.playNext)
  const addToQueue = usePlayer((s) => s.addToQueue)
  const push = useToastStore((s) => s.push)
  const setLiked = useLikes((s) => s.setLiked)
  const closeNowPlaying = useUI((s) => s.closeNowPlaying)
  const { tracks } = req
  const one = tracks.length === 1 ? tracks[0] : null
  const oneLiked = useIsLiked(one?.id)
  const heading = req.title ?? one?.title ?? `${tracks.length} songs`
  const queued = one ? `"${one.title}"` : `${tracks.length} songs`

  const go = (to: string) => () => {
    closeNowPlaying()
    navigate(to)
  }
  const artistTo = req.artistTo ?? (one?.artistId ? `/artist/library/${one.artistId}` : undefined)
  const albumTo = req.albumTo ?? (one?.albumId ? `/album/library/${one.albumId}` : undefined)

  const items: TrackMenuItem[] = [
    { label: 'Play next', icon: 'play-next', run: () => { playNext(tracks); push(`${queued} will play next`, 'success') } },
    { label: 'Add to queue', icon: 'queue-add', run: () => { addToQueue(tracks); push(`Added ${queued} to the queue`, 'success') } },
    one
      ? { label: oneLiked ? 'Remove from Liked Songs' : 'Add to Liked Songs', icon: oneLiked ? 'heart' : 'heart-outline', run: () => void setLiked([one], !oneLiked) }
      : { label: 'Add all to Liked Songs', icon: 'heart-outline', run: () => void setLiked(tracks, true) },
    { label: 'Add to playlist…', icon: 'plus', run: () => onAdd(tracks) },
    ...(one ? [{ label: 'Start radio', icon: 'radio' as const, run: () => void startRadio({ kind: 'track', id: one.id, title: one.title, artist: one.artist }) }] : []),
    ...(req.extra ?? []),
    ...(one && artistTo ? [{ label: 'Go to artist', icon: 'artist' as const, run: go(artistTo) }] : []),
    ...(one && albumTo ? [{ label: 'Go to album', icon: 'album' as const, run: go(albumTo) }] : []),
  ]

  // Keep the menu on screen: opened near an edge it grows the other way.
  useLayoutEffect(() => {
    const h = ref.current?.offsetHeight ?? 0
    const fromButton = req.x > window.innerWidth - WIDTH - 8
    setPos({
      left: Math.max(8, fromButton ? req.x - WIDTH : req.x),
      top: Math.max(8, Math.min(req.y, window.innerHeight - h - 8)),
    })
  }, [req.x, req.y])

  useEffect(() => {
    const before = document.activeElement as HTMLElement | null
    const all = () => Array.from(ref.current?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])
    all()[0]?.focus({ preventScroll: true })
    const onKey = (e: KeyboardEvent) => {
      const list = all()
      const i = list.indexOf(document.activeElement as HTMLElement)
      const to = { ArrowDown: (i + 1) % list.length, ArrowUp: (i - 1 + list.length) % list.length, Home: 0, End: list.length - 1 }[e.key]
      if (to !== undefined) {
        e.preventDefault()
        list[to]?.focus()
      } else if (e.key === 'Escape' || e.key === 'Tab') {
        e.preventDefault()
        e.stopPropagation()
        onClose()
      }
    }
    document.addEventListener('keydown', onKey, true)
    window.addEventListener('resize', onClose)
    return () => {
      document.removeEventListener('keydown', onKey, true)
      window.removeEventListener('resize', onClose)
      if (before?.isConnected) before.focus({ preventScroll: true })
    }
  }, [onClose])

  return createPortal(
    <>
      <div
        data-testid="track-menu-backdrop"
        className="fixed inset-0 z-[60] max-md:bg-black/50"
        aria-hidden="true"
        onClick={onClose}
        onContextMenu={(e) => { e.preventDefault(); onClose() }}
      />
      <div
        ref={ref}
        role="menu"
        aria-label={`Options for ${heading}`}
        style={{ '--x': `${pos?.left ?? 0}px`, '--y': `${pos?.top ?? 0}px`, visibility: pos ? undefined : 'hidden' } as React.CSSProperties}
        className={[
          'fixed z-[61] border border-white/[.06] bg-raised p-1 shadow-pop md:bg-raised/95 md:backdrop-blur-xl',
          'max-md:inset-x-0 max-md:bottom-0 max-md:max-h-[85dvh] max-md:overflow-y-auto max-md:rounded-t-2xl max-md:p-2 max-md:pb-[calc(env(safe-area-inset-bottom)+12px)]',
          'md:left-[var(--x)] md:top-[var(--y)] md:w-60 md:rounded-xl',
        ].join(' ')}
      >
        <div className="flex items-center gap-3 px-3 pb-3 pt-2 md:hidden">
          <Cover src={trackCoverUrl(tracks[0], 80) || undefined} alt="" size={44} rounded="md" />
          <div className="min-w-0">
            <div className="truncate text-sm font-bold text-text-primary">{heading}</div>
            <div className="truncate text-xs text-text-secondary">{tracks[0].artist}</div>
          </div>
        </div>
        {items.map((it) => (
          <button
            key={it.label}
            type="button"
            role="menuitem"
            onClick={() => { onClose(); it.run() }}
            className="flex w-full items-center gap-3 rounded-lg px-3 py-3 text-left text-sm text-text-primary hover:bg-raised-hover focus-visible:bg-raised-hover focus-visible:outline-none md:py-2"
          >
            <Icon name={it.icon} className="h-4 w-4 flex-none text-text-secondary" />
            <span className="truncate">{it.label}</span>
          </button>
        ))}
      </div>
    </>,
    document.body,
  )
}

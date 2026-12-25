import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import type { Track } from '../../lib/types'
import { formatDuration } from '../../lib/types'
import { trackCoverUrl } from '../../lib/libraryApi'
import { useConnection } from '../../lib/connection'
import { useOffline } from '../../lib/offlineStore'
import { openTrackMenu, type TrackMenuItem } from '../../lib/trackMenuStore'
import { LikeButton } from '../LikeButton'
import { Cover } from './Cover'
import { Equalizer } from './Equalizer'
import { Icon } from './Icon'

interface TrackRowProps {
  track: Track
  index?: number
  active?: boolean
  playing?: boolean
  onPlay: () => void
  right?: ReactNode
  /** Direct cover image URL (e.g. an external Spotify image). Overrides the
   *  library coverArtId proxy URL — external results have a URL, not a cover id. */
  coverSrc?: string
  /** Fixed grid width for the right slot. Default 'auto' sizes to content — but
   *  when the right content changes width (e.g. a download badge cycling through
   *  states), 'auto' reflows the title/album columns. Pass a fixed width to keep
   *  them anchored. */
  rightWidth?: string
  /** Override the artist cell with a pre-built node (e.g. a Link for external results). */
  artistNode?: ReactNode
  /** Override the album cell with a pre-built node (e.g. a Link for external results). */
  albumNode?: ReactNode
  /** Override the artist link destination. When provided, replaces /artist/library/:artistId. */
  artistTo?: string
  /** Override the album link destination. When provided, replaces /album/library/:albumId. */
  albumTo?: string
  /** Small muted caption appended to the artist line (e.g. "Played 5×"). Layout-stable. */
  caption?: ReactNode
  /** 'album' drops the per-row cover and album column — on an album page every
   *  row would repeat the same artwork and album name. The hover play button
   *  moves into the index cell. */
  variant?: 'default' | 'album'
  /** Extra song-menu entries for where this row is shown. */
  menuExtra?: TrackMenuItem[]
  /** The song can't be played here (it left the library). */
  unavailable?: boolean
}

export function TrackRow({ track, index, active = false, playing, onPlay, right, coverSrc, rightWidth = 'auto', artistNode, albumNode, artistTo, albumTo, caption, variant = 'default', menuExtra, unavailable = false }: TrackRowProps) {
  const compact = variant === 'album'
  // coverSrc overrides (external Spotify images); otherwise use album cover directly
  // (album art reliably resolves; per-song embedded art is usually absent).
  const src = coverSrc ?? trackCoverUrl(track, 80)
  const savedOffline = useOffline((s) => !!track.id && s.saved[track.id] !== undefined)

  // Without a connection only saved songs play.
  const unreachable = useConnection((s) => !s.online) && !!track.id && !savedOffline

  // Songs in the library have a menu: "⋯", or right-click anywhere on the row.
  const openMenu = (e: React.MouseEvent<HTMLElement>) => {
    if (track.id) openTrackMenu(e, { tracks: [track], extra: menuExtra, artistTo, albumTo })
  }

  function handleKeyDown(e: React.KeyboardEvent<HTMLDivElement>) {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      onPlay()
    }
  }

  // Touch devices have no double-click or hover-play affordance: a single tap
  // on the row plays. Pointer devices keep double-click (single click selects).
  function handleTap() {
    if (typeof window.matchMedia === 'function' && window.matchMedia('(hover: none)').matches) onPlay()
  }

  return (
    <div
      role="button"
      tabIndex={0}
      onDoubleClick={onPlay}
      onClick={handleTap}
      onKeyDown={handleKeyDown}
      onContextMenu={openMenu}
      className={[
        // Phones: index · cover · title · right · menu. The album, heart and duration
        // columns only exist from md up, and the right slot sizes to its content
        // there — a fixed desktop template would squeeze the title to nothing.
        'group w-full grid items-center gap-2.5 px-2 py-2 rounded-md text-left',
        compact
          ? 'grid-cols-[20px_minmax(0,1fr)_auto_36px] md:grid-cols-[26px_minmax(0,1fr)_var(--row-right)_28px_44px_28px]'
          : 'grid-cols-[20px_40px_minmax(0,1fr)_auto_36px] md:grid-cols-[26px_40px_minmax(0,1fr)_minmax(0,1fr)_var(--row-right)_28px_44px_28px]',
        'md:gap-3.5 md:px-2.5',
        'transition-colors duration-200 hover:bg-white/[.07] cursor-default',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
        active ? 'text-accent bg-accent/[.07]' : 'text-text-primary',
        unavailable || unreachable ? 'opacity-50' : '',
      ].join(' ')}
      style={{ '--row-right': rightWidth } as React.CSSProperties}
    >
      {/* Lead: index or Equalizer when active */}
      <span className="relative grid h-7 place-items-center text-sm font-bold text-text-muted">
        {active ? (
          <Equalizer playing={playing} />
        ) : (
          <span className={compact ? 'md:group-hover:invisible' : undefined}>{index !== undefined ? index + 1 : ''}</span>
        )}
        {compact && (
          <button
            type="button"
            aria-label={`Play ${track.title}`}
            onClick={(e) => { e.stopPropagation(); onPlay() }}
            onDoubleClick={(e) => e.stopPropagation()}
            className={[
              'absolute inset-0 hidden place-items-center rounded-md text-text-primary',
              active ? '' : 'md:group-hover:inline-grid',
              'focus-visible:inline-grid focus-visible:bg-raised focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
            ].join(' ')}
          >
            <Icon name="play" className="w-3.5 h-3.5" />
          </button>
        )}
      </span>

      {/* Cover — with hover play button overlaid */}
      {!compact && (
      <div className="relative flex-none">
        <Cover src={src} alt={track.title} size={40} rounded="md" />
        {/* Hover play button: hidden by default, revealed on row hover */}
        <button
          type="button"
          aria-label={`Play ${track.title}`}
          onClick={(e) => { e.stopPropagation(); onPlay() }}
          onDoubleClick={(e) => e.stopPropagation()}
          className={[
            'absolute inset-0 rounded-md',
            'inline-grid place-items-center',
            'bg-surface/60',
            'text-text-primary',
            'opacity-0 group-hover:opacity-100',
            'transition-opacity duration-150',
            'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:opacity-100',
          ].join(' ')}
        >
          <Icon name="play" className="w-4 h-4" />
        </button>
      </div>
      )}

      {/* Title + Artist */}
      <span className="min-w-0">
        <span className="block truncate text-sm font-semibold leading-snug">
          {track.title}
        </span>
        <span className="block truncate text-xs text-text-secondary mt-0.5">
          {savedOffline && (
            <Icon name="offline" aria-label="Saved on this device" className="mr-1 inline-block align-[-2px] text-[13px] text-accent" />
          )}
          {artistNode ?? ((artistTo ?? (track.artistId ? `/artist/library/${track.artistId}` : null)) ? (
            <Link
              to={artistTo ?? `/artist/library/${track.artistId}`}
              onClick={(e) => e.stopPropagation()}
              onDoubleClick={(e) => e.stopPropagation()}
              className="hover:underline focus-visible:outline-none focus-visible:underline"
            >
              {track.artist}
            </Link>
          ) : (
            track.artist
          ))}
          {caption ? (
            <span className="text-text-muted">
              <span aria-hidden="true"> · </span>
              {caption}
            </span>
          ) : null}
        </span>
      </span>

      {/* Album */}
      {!compact && (
      <span className="truncate text-sm text-text-secondary hidden md:block">
        {albumNode ?? ((albumTo ?? (track.albumId ? `/album/library/${track.albumId}` : null)) ? (
          <Link
            to={albumTo ?? `/album/library/${track.albumId}`}
            onClick={(e) => e.stopPropagation()}
            onDoubleClick={(e) => e.stopPropagation()}
            className="hover:underline focus-visible:outline-none focus-visible:underline"
          >
            {track.album}
          </Link>
        ) : (
          track.album
        ))}
      </span>
      )}

      {/* Right slot (Phase 5: download badge) */}
      <span className="flex min-w-0 items-center justify-end gap-2">
        {right}
      </span>

      {/* Heart — songs in the library only. A liked song keeps it in view. */}
      <span className="hidden items-center justify-center md:flex">
        {track.id ? (
          <LikeButton track={track} className="aria-[pressed=false]:opacity-0 aria-[pressed=false]:group-hover:opacity-100" />
        ) : null}
      </span>

      {/* Duration */}
      <span className="hidden text-sm text-text-muted text-right tabular-nums md:block">
        {formatDuration(track.durationMs)}
      </span>

      {/* Song menu */}
      <span className="flex items-center justify-center">
        {track.id ? (
          <button
            type="button"
            aria-label={`More options for ${track.title}`}
            aria-haspopup="menu"
            onClick={openMenu}
            onDoubleClick={(e) => e.stopPropagation()}
            className={[
              'inline-grid h-9 w-9 place-items-center rounded-full text-lg md:h-7 md:w-7',
              'text-text-secondary hover:text-text-primary',
              // Touch has no hover, so the button stays visible below md.
              'md:opacity-0 md:group-hover:opacity-100',
              'transition-opacity duration-150',
              'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:opacity-100',
            ].join(' ')}
          >
            <Icon name="more" />
          </button>
        ) : null}
      </span>
    </div>
  )
}

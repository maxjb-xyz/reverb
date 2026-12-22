import { useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import type { Track } from '../../lib/types'
import { formatDuration } from '../../lib/types'
import { trackCoverUrl } from '../../lib/libraryApi'
import { trackLikeRef } from '../../lib/likesApi'
import type { LikeRef } from '../../lib/likesApi'
import { AddToPlaylistMenu } from '../AddToPlaylistMenu'
import { LikeButton } from '../LikeButton'
import { TrackMenu } from '../TrackMenu'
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
  /** False when the track has an id but is not in the library, so it can't be queued. */
  queueable?: boolean
  /** What the heart is about. Defaults to the library song; pass it for a song
   *  that is not in the library. */
  likeRef?: LikeRef
}

export function TrackRow({ track, index, active = false, playing, onPlay, right, coverSrc, rightWidth = 'auto', artistNode, albumNode, artistTo, albumTo, caption, variant = 'default', queueable = true, likeRef }: TrackRowProps) {
  const compact = variant === 'album'
  // coverSrc overrides (external Spotify images); otherwise use album cover directly
  // (album art reliably resolves; per-song embedded art is usually absent).
  const src = coverSrc ?? trackCoverUrl(track, 80)
  const [menuOpen, setMenuOpen] = useState(false)
  const likeItem = likeRef ?? (track.id ? trackLikeRef(track) : null)

  function handleKeyDown(e: React.KeyboardEvent<HTMLDivElement>) {
    if (e.target !== e.currentTarget) return // a button or link inside the row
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
    <>
    <div
      role="button"
      tabIndex={0}
      onDoubleClick={onPlay}
      onClick={handleTap}
      onKeyDown={handleKeyDown}
      className={[
        // Phones: index · cover · title · right · more. The album and duration
        // columns only exist from md up, and the right slot sizes to its content
        // there — a fixed desktop template would squeeze the title to nothing.
        'group w-full grid items-center gap-2.5 px-2 py-2 rounded-md text-left',
        compact
          ? 'grid-cols-[20px_minmax(0,1fr)_auto_28px] md:grid-cols-[26px_minmax(0,1fr)_var(--row-right)_92px_44px]'
          : 'grid-cols-[20px_40px_minmax(0,1fr)_auto_28px] md:grid-cols-[26px_40px_minmax(0,1fr)_minmax(0,1fr)_var(--row-right)_92px_44px]',
        'md:gap-3.5 md:px-2.5',
        'transition-colors duration-200 hover:bg-white/[.07] cursor-default',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
        active ? 'text-accent bg-accent/[.07]' : 'text-text-primary',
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

      {/* Like, Add to playlist and More — only for owned tracks (truthy track.id).
          Phones have room for one button: More, which also holds the other two.
          A song with no id has no menu, so there the heart is that button. */}
      <span className="flex items-center justify-center">
        {track.id ? (
          <>
          <LikeButton
            item={likeItem!}
            className="hidden md:inline-grid"
            idleClassName="md:opacity-0 md:group-hover:opacity-100"
          />
          <button
            type="button"
            aria-label="Add to playlist"
            onClick={(e) => { e.stopPropagation(); setMenuOpen(true) }}
            onDoubleClick={(e) => e.stopPropagation()}
            className={[
              'hidden md:inline-grid place-items-center w-7 h-7 rounded-md',
              'text-text-muted hover:text-text-primary',
              'md:opacity-0 md:group-hover:opacity-100',
              'transition-opacity duration-150',
              'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:opacity-100',
            ].join(' ')}
          >
            <Icon name="plus" className="w-3.5 h-3.5" />
          </button>
          <TrackMenu
            track={track}
            queueable={queueable}
            likeRef={likeRef}
            onAddToPlaylist={() => setMenuOpen(true)}
            artistTo={artistTo ?? (track.artistId ? `/artist/library/${track.artistId}` : undefined)}
            // An album page doesn't need a link to itself.
            albumTo={compact ? undefined : albumTo ?? (track.albumId ? `/album/library/${track.albumId}` : undefined)}
          />
          </>
        ) : likeItem ? (
          <LikeButton item={likeItem} />
        ) : null}
      </span>

      {/* Duration */}
      <span className="hidden text-sm text-text-muted text-right tabular-nums md:block">
        {formatDuration(track.durationMs)}
      </span>
    </div>
    {menuOpen && <AddToPlaylistMenu track={track} onClose={() => setMenuOpen(false)} />}
    </>
  )
}

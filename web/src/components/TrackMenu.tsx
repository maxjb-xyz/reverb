import { useCallback, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { trackLikeRef } from '../lib/likesApi'
import type { LikeRef } from '../lib/likesApi'
import { toggleLike, useLiked } from '../lib/likesStore'
import type { Track } from '../lib/types'
import { MenuItem } from './MenuItem'
import { PortalMenu } from './PortalMenu'
import { QueueMenuItems } from './QueueMenu'
import { Icon } from './ui/Icon'

interface TrackMenuProps {
  track: Track
  onAddToPlaylist: () => void
  /** Where the artist and album rows lead; left out when unknown. */
  artistTo?: string
  albumTo?: string
  /** False for a song that is not in the library yet and cannot play. */
  queueable?: boolean
  /** What Like is about. Defaults to the library song. */
  likeRef?: LikeRef
}

/** Its own component, so only an open menu asks whether the song is liked. */
function LikeMenuItem({ item, onDone }: { item: LikeRef; onDone: () => void }) {
  const liked = useLiked(item)
  return (
    <MenuItem icon={liked ? 'heart' : 'heart-outline'} onSelect={() => { onDone(); void toggleLike(item) }}>
      {liked ? 'Remove from Liked Songs' : 'Add to Liked Songs'}
    </MenuItem>
  )
}

/** The "More" button of a track row and its menu. */
export function TrackMenu({ track, onAddToPlaylist, artistTo, albumTo, queueable = true, likeRef }: TrackMenuProps) {
  const navigate = useNavigate()
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  const close = useCallback(() => setOpen(false), [])
  const pick = (action: () => void) => () => {
    close()
    action()
  }

  return (
    <>
      <button
        ref={trigger}
        type="button"
        aria-label={`More for ${track.title}`}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={(e) => { e.stopPropagation(); setOpen((o) => !o) }}
        onDoubleClick={(e) => e.stopPropagation()}
        className={[
          'inline-grid h-7 w-7 place-items-center rounded-md',
          'text-text-muted hover:text-text-primary',
          // Touch has no hover, so the button stays visible below md.
          open ? '' : 'md:opacity-0 md:group-hover:opacity-100',
          'transition-opacity duration-150',
          'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:opacity-100',
        ].join(' ')}
      >
        <Icon name="more" className="h-4 w-4" />
      </button>
      {open && (
        // React events bubble out of the portal to the row, which plays on
        // double-click and on tap.
        <span onClick={(e) => e.stopPropagation()} onDoubleClick={(e) => e.stopPropagation()}>
          <PortalMenu triggerRef={trigger} onClose={close} label={`Options for ${track.title}`} widthClass="w-52" keyboard>
            <div className="p-1">
              {queueable && <QueueMenuItems tracks={[track]} onDone={close} />}
              <LikeMenuItem item={likeRef ?? trackLikeRef(track)} onDone={close} />
              <MenuItem icon="plus" onSelect={pick(onAddToPlaylist)}>Add to playlist</MenuItem>
              {artistTo && <MenuItem icon="mic" onSelect={pick(() => navigate(artistTo))}>Go to artist</MenuItem>}
              {albumTo && <MenuItem icon="music" onSelect={pick(() => navigate(albumTo))}>Go to album</MenuItem>}
            </div>
          </PortalMenu>
        </span>
      )}
    </>
  )
}

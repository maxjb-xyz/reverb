import { toggleLike, useIsLiked } from '../lib/likesStore'
import type { Track } from '../lib/types'
import { Icon } from './ui/Icon'

interface Props {
  track: Track
  /** sm in rows and the desktop bar, md on the phone player. */
  size?: 'sm' | 'md'
  className?: string
}

/** The heart: adds a song to Liked Songs, or takes it out. */
export function LikeButton({ track, size = 'sm', className }: Props) {
  const liked = useIsLiked(track.id)
  const label = liked ? 'Remove from Liked Songs' : 'Add to Liked Songs'
  return (
    <button
      type="button"
      aria-label={label}
      aria-pressed={liked}
      title={label}
      onClick={(e) => {
        e.stopPropagation()
        void toggleLike(track)
      }}
      onDoubleClick={(e) => e.stopPropagation()}
      className={[
        'inline-grid flex-none place-items-center rounded-full transition-[color,transform,opacity] duration-150 active:scale-90',
        'focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
        liked ? 'text-accent' : 'text-text-secondary hover:text-text-primary',
        size === 'sm' ? 'h-7 w-7 text-base' : 'h-11 w-11 text-xl',
        className,
      ].filter(Boolean).join(' ')}
    >
      <Icon name={liked ? 'heart' : 'heart-outline'} />
    </button>
  )
}

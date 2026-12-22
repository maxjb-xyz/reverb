import type { LikeRef } from '../lib/likesApi'
import { toggleLike, useLiked } from '../lib/likesStore'
import { Icon } from './ui/Icon'

interface Props {
  item: LikeRef
  /** sm for rows and the desktop bar, md for pages, lg for the phone player. */
  size?: 'sm' | 'md' | 'lg'
  className?: string
  /** Classes for a heart that is not liked, such as one that shows on hover. */
  idleClassName?: string
}

const SIZES = { sm: 'h-7 w-7 text-base', md: 'h-10 w-10 text-xl', lg: 'h-11 w-11 text-xl' }

/** The heart. Filled when the user likes the item. */
export function LikeButton({ item, size = 'sm', className, idleClassName }: Props) {
  const liked = useLiked(item)
  return (
    <button
      type="button"
      aria-label={`Like ${item.title}`}
      aria-pressed={liked}
      title={liked ? 'Remove from your likes' : 'Like'}
      onClick={(e) => {
        e.stopPropagation() // a track row plays on tap
        void toggleLike(item)
      }}
      onDoubleClick={(e) => e.stopPropagation()}
      className={[
        'inline-grid flex-none place-items-center rounded-full transition-[color,opacity] duration-150',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:opacity-100',
        liked ? 'text-accent' : 'text-text-secondary hover:text-text-primary',
        SIZES[size],
        className,
        liked ? '' : idleClassName,
      ].filter(Boolean).join(' ')}
    >
      <Icon name={liked ? 'heart' : 'heart-outline'} />
    </button>
  )
}

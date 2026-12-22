import { useNavigate } from 'react-router-dom'
import { useLikedSongCount } from '../lib/likesApi'
import { Icon } from './ui/Icon'

/** The pinned way into Liked Songs, above the lists in the rail and Library. */
export function LikedSongsEntry({ className }: { className?: string }) {
  const navigate = useNavigate()
  const count = useLikedSongCount()
  return (
    <button
      type="button"
      aria-label="Liked Songs"
      onClick={() => navigate('/liked')}
      className={[
        'flex w-full items-center gap-3 rounded-md p-2 text-left transition-colors hover:bg-raised',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
        className,
      ].filter(Boolean).join(' ')}
    >
      <LikedSongsArt className="h-12 w-12 flex-none text-xl" />
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm font-semibold text-text-primary">Liked Songs</span>
        <span className="mt-0.5 block truncate text-xs text-text-secondary">
          {count === undefined ? 'Songs you like' : `${count} ${count === 1 ? 'song' : 'songs'}`}
        </span>
      </span>
    </button>
  )
}

/** Stands in for a cover. Size it with `className`. */
export function LikedSongsArt({ className }: { className?: string }) {
  return (
    <span aria-hidden="true" className={['grid place-items-center rounded-md bg-accent/20 text-accent', className].filter(Boolean).join(' ')}>
      <Icon name="heart" />
    </span>
  )
}

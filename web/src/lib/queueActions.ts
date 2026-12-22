import { usePlayer } from './playerStore'
import { useToastStore } from './toastStore'
import type { Track } from './types'

// Queue songs from a menu and say what happened.

const what = (tracks: Track[], count: number) => (count === 1 ? `"${tracks[0].title}"` : `${count} songs`)

/** Queue tracks right after the current song. */
export function playNext(tracks: Track[]): void {
  if (tracks.length === 0) return
  const { placed, count } = usePlayer.getState().enqueueNext(tracks)
  const push = useToastStore.getState().push
  if (placed === 'next') push(`Playing next: ${what(tracks, count)}`, 'success')
  else {
    push(
      `Added ${what(tracks, count)} to the end of the queue. The device playing runs an older version of Reverb; reload it there to use Play next.`,
      'info',
    )
  }
}

/** Queue tracks at the end. */
export function addToQueue(tracks: Track[]): void {
  if (tracks.length === 0) return
  const { count } = usePlayer.getState().enqueueAll(tracks)
  useToastStore.getState().push(`Added ${what(tracks, count)} to the queue`, 'success')
}

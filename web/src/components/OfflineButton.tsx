import { useState } from 'react'
import { useOffline, useOfflineList } from '../lib/offlineStore'
import type { Track } from '../lib/types'
import { ConfirmDialog } from './ui/ConfirmDialog'
import { Icon } from './ui/Icon'
import { ProgressRing } from './ui/ProgressRing'

interface Props {
  /** "likes", "album:<id>" or "playlist:<id>". */
  listKey: string
  name: string
  coverArtId?: string
  tracks: Track[]
}

/** Saves an album or playlist on this device for listening without a connection. */
export function OfflineButton({ listKey, name, coverArtId, tracks }: Props) {
  const supported = useOffline((s) => s.supported)
  const problem = useOffline((s) => s.problem)
  const saveList = useOffline((s) => s.saveList)
  const removeList = useOffline((s) => s.removeList)
  const resume = useOffline((s) => s.resume)
  const state = useOfflineList(listKey)
  const [confirming, setConfirming] = useState(false)
  // Browsers only allow this over HTTPS; Settings says so.
  if (!supported || (tracks.length === 0 && !state)) return null

  const done = state !== null && state.saved >= state.total
  const stuck = state !== null && !done && problem !== null
  const label = !state
    ? `Save ${name} on this device`
    : done
      ? `Remove ${name} from this device`
      : stuck
        ? problem === 'full'
          ? 'No space left on this device. Try again'
          : "Some songs couldn't be saved. Try again"
        : `Saving ${name}: ${state.saved} of ${state.total}`

  return (
    <>
      <button
        type="button"
        aria-label={label}
        title={label}
        aria-pressed={state !== null}
        onClick={() => {
          if (!state) saveList({ key: listKey, name, coverArtId }, tracks)
          else if (stuck) resume()
          else setConfirming(true)
        }}
        className={[
          'inline-grid h-10 w-10 flex-none place-items-center rounded-full text-2xl transition-colors',
          'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
          stuck ? 'text-error' : state ? 'text-accent' : 'text-text-secondary hover:text-text-primary',
        ].join(' ')}
      >
        {state && !done && !stuck ? (
          <ProgressRing size={24} value={state.total ? (state.saved / state.total) * 100 : 0} />
        ) : (
          <Icon name={stuck ? 'warn' : 'offline'} />
        )}
      </button>
      <ConfirmDialog
        open={confirming}
        title={`Remove "${name}" from this device?`}
        body="It stays in your library. You'll need a connection to play it."
        confirmLabel="Remove"
        onCancel={() => setConfirming(false)}
        onConfirm={() => {
          setConfirming(false)
          void removeList(listKey)
        }}
      />
    </>
  )
}

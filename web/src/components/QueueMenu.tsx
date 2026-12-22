import { useCallback, useRef, useState } from 'react'
import { addToQueue, playNext } from '../lib/queueActions'
import type { Track } from '../lib/types'
import { MenuItem } from './MenuItem'
import { PortalMenu } from './PortalMenu'
import { IconButton } from './ui/IconButton'

/** The two queue rows, for any menu about one or more tracks. */
export function QueueMenuItems({ tracks, onDone }: { tracks: Track[]; onDone: () => void }) {
  const run = (action: (t: Track[]) => void) => () => {
    onDone()
    action(tracks)
  }
  return (
    <>
      <MenuItem icon="next" disabled={tracks.length === 0} onSelect={run(playNext)}>Play next</MenuItem>
      <MenuItem icon="queue" disabled={tracks.length === 0} onSelect={run(addToQueue)}>Add to queue</MenuItem>
    </>
  )
}

/** "More" button for a whole album or mix. */
export function QueueMenu({ name, tracks }: { name: string; tracks: Track[] }) {
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLSpanElement>(null)
  const close = useCallback(() => setOpen(false), [])
  return (
    <>
      <span ref={trigger} className="inline-flex">
        <IconButton
          name="more"
          label={`More for ${name}`}
          active={open}
          disabled={tracks.length === 0}
          onClick={() => setOpen((o) => !o)}
        />
      </span>
      {open && (
        <PortalMenu triggerRef={trigger} onClose={close} label={`Options for ${name}`} keyboard>
          <div className="p-1">
            <QueueMenuItems tracks={tracks} onDone={close} />
          </div>
        </PortalMenu>
      )}
    </>
  )
}

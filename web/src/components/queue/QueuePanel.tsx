import { useUI } from '../../lib/uiStore'
import { IconButton } from '../ui/IconButton'
import { QueueList } from './QueueList'

/** The desktop queue, in the right-hand slot. */
export function QueuePanel() {
  const closePanel = useUI((s) => s.closePanel)
  return (
    <aside
      data-testid="queue-panel"
      aria-label="Queue"
      className="absolute inset-y-0 right-0 z-20 flex h-full w-80 flex-col border-l border-border-subtle bg-surface md:relative md:inset-auto"
    >
      <div className="flex items-center justify-between px-4 py-3.5">
        <h2 className="text-sm font-bold text-text-primary">Queue</h2>
        <IconButton name="x" label="Close panel" size="sm" onClick={closePanel} />
      </div>
      <div className="flex-1 overflow-y-auto px-2 pb-4">
        <QueueList />
      </div>
    </aside>
  )
}

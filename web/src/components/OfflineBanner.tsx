import { Link } from 'react-router-dom'
import { useConnection } from '../lib/connection'
import { useOffline } from '../lib/offlineStore'
import { Icon } from './ui/Icon'

/** Says why most things don't work while the server is out of reach, and what still does. */
export function OfflineBanner() {
  const online = useConnection((s) => s.online)
  const hasMusic = useOffline((s) => Object.keys(s.saved).length > 0)
  if (online) return null
  return (
    <div role="status" className="mb-4 flex items-center gap-3 rounded-lg border border-border-subtle bg-raised px-4 py-2.5 text-sm text-text-secondary">
      <Icon name="offline" className="flex-none text-lg" />
      <span className="flex-1">Can't reach Reverb. {hasMusic ? 'Music saved on this device still plays.' : 'It will reconnect by itself.'}</span>
      {hasMusic && (
        <Link to="/library?view=offline" className="flex-none font-semibold text-text-primary hover:underline">
          Show saved music
        </Link>
      )}
    </div>
  )
}

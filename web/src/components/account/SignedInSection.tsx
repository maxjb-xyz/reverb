import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button } from '../ui'
import { Skeleton } from '../ui/Skeleton'
import { ApiError } from '../../lib/api'
import { endSession, listSessions, SESSIONS_KEY, type AccountSession } from '../../lib/accountApi'

/** When a session was last used, in words. */
function lastUsed(ts: number): string {
  const min = Math.floor((Date.now() / 1000 - ts) / 60)
  if (min < 5) return 'Active now'
  if (min < 60) return `Last used ${min}m ago`
  const hours = Math.floor(min / 60)
  if (hours < 24) return `Last used ${hours}h ago`
  const days = Math.floor(hours / 24)
  return days === 1 ? 'Last used yesterday' : `Last used ${days} days ago`
}

function signedInOn(ts: number): string {
  return `Signed in ${new Date(ts * 1000).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })}`
}

// Settings > Sessions: every browser and app signed in to this account.
export function SignedInSection() {
  const qc = useQueryClient()
  const sessions = useQuery({ queryKey: SESSIONS_KEY, queryFn: listSessions })
  const end = useMutation({
    mutationFn: async (s: AccountSession) => {
      try {
        await endSession(s.id)
      } catch (e) {
        // Already gone (it expired, or was ended elsewhere): that's what was asked for.
        if (!(e instanceof ApiError && e.status === 404)) throw e
      }
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: SESSIONS_KEY }),
  })

  return (
    <section aria-labelledby="signed-in-title" className="py-5">
      <h2 id="signed-in-title" className="text-sm font-bold text-text-primary">Where you&apos;re signed in</h2>
      <p className="mt-0.5 text-xs text-text-secondary">
        Sign out anything you don&apos;t recognize, then change your password.
      </p>

      {sessions.isPending && (
        <div className="mt-4 space-y-3" role="status" aria-label="Loading sessions">
          <Skeleton className="h-10 w-full" />
          <Skeleton className="h-10 w-full" />
        </div>
      )}

      {sessions.isError && (
        <div className="mt-4 flex items-center gap-3" role="alert">
          <span className="text-xs font-medium text-error">Couldn&apos;t load your sessions.</span>
          <Button size="sm" onClick={() => void sessions.refetch()}>Try again</Button>
        </div>
      )}

      {sessions.data?.length === 0 && (
        <p className="mt-4 text-xs text-text-secondary">No active sessions.</p>
      )}

      {!!sessions.data?.length && (
        <ul className="mt-3 divide-y divide-border-subtle">
          {sessions.data.map((s) => {
            const name = s.deviceName || 'Unknown device'
            const ending = end.isPending && end.variables.id === s.id
            return (
              <li key={s.id} className="flex items-center gap-4 py-3">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-sm font-semibold text-text-primary">{name}</span>
                    {s.current && (
                      <span className="flex-none rounded-full bg-accent px-2 py-0.5 text-xs font-semibold text-on-accent">
                        This device
                      </span>
                    )}
                  </div>
                  <div className="mt-0.5 text-xs text-text-secondary">
                    {lastUsed(s.lastUsedAt)} · {signedInOn(s.createdAt)}
                  </div>
                </div>
                {!s.current && (
                  <Button
                    size="sm"
                    disabled={end.isPending}
                    aria-label={`Sign out ${name}`}
                    onClick={() => end.mutate(s)}
                  >
                    {ending ? 'Signing out…' : 'Sign out'}
                  </Button>
                )}
              </li>
            )
          })}
        </ul>
      )}

      {end.isError && (
        <p className="mt-2 text-xs font-medium text-error" role="alert">
          Couldn&apos;t sign out {end.variables.deviceName || 'that device'}. Try again.
        </p>
      )}
    </section>
  )
}

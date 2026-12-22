import { Segmented } from '../ui'
import { useFollowPrefs, useSaveFollowPrefs } from '../../lib/followApi'
import { useToastStore } from '../../lib/toastStore'

/** Whether new releases from followed artists send a notification. */
export function FollowSettings() {
  const { data } = useFollowPrefs()
  const save = useSaveFollowPrefs()
  const push = useToastStore((s) => s.push)
  if (!data) return null
  const current = save.isPending && save.variables ? save.variables : data
  return (
    <section aria-label="New release alerts" className="flex flex-col gap-3 border-b border-border-subtle pb-5 sm:flex-row sm:items-center sm:gap-5">
      <div className="min-w-0 flex-1">
        <div className="text-sm font-bold text-text-primary">New release alerts</div>
        <div className="mt-0.5 text-xs text-text-secondary">
          Get a notification when an artist you follow releases something. Reverb checks once a day and never downloads it for you.
        </div>
      </div>
      <div className="flex-none">
        <Segmented
          options={[
            { value: 'on', label: 'On' },
            { value: 'off', label: 'Off' },
          ]}
          value={current.notify ? 'on' : 'off'}
          onChange={(v) => save.mutate({ notify: v === 'on' }, { onError: () => push("Couldn't save the alert setting", 'error') })}
        />
      </div>
    </section>
  )
}

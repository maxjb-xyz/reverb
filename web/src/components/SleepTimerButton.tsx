import { useCallback, useRef, useState } from 'react'
import { useRemoteDeviceName } from '../lib/playbackSession'
import {
  SLEEP_MINUTES,
  cancelSleepTimer,
  formatRemaining,
  sleepAtEndOfSong,
  startSleepTimer,
  useSleepTimer,
} from '../lib/sleepTimer'
import { MenuItem } from './MenuItem'
import { PortalMenu } from './PortalMenu'
import { Icon } from './ui/Icon'

/** Sleep timer button and menu. Shows the time left while a timer runs. */
export function SleepTimerButton({ size = 'sm' }: { size?: 'sm' | 'md' }) {
  const mode = useSleepTimer((s) => s.mode)
  const remainingMs = useSleepTimer((s) => s.remainingMs)
  const remoteName = useRemoteDeviceName()
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  const close = useCallback(() => setOpen(false), [])
  const pick = (action: () => void) => () => {
    close()
    action()
  }
  const left = mode === 'time' ? formatRemaining(remainingMs) : mode === 'track' ? 'End of song' : ''

  return (
    <>
      <button
        ref={trigger}
        type="button"
        aria-label={left ? `Sleep timer: ${left}` : 'Sleep timer'}
        title="Sleep timer"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className={[
          'rvb-press inline-flex flex-none items-center justify-center gap-1 rounded-full transition-colors',
          'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
          size === 'sm' ? 'h-7 min-w-7 text-base hover:bg-white/[.06]' : 'h-11 min-w-11 text-xl',
          left ? 'px-1.5 text-accent' : 'text-text-secondary hover:text-text-primary',
        ].join(' ')}
      >
        <Icon name="moon" />
        {/* The bar has no room for the time on small windows; the colour shows it runs. */}
        {left && <span className={`${size === 'sm' ? 'hidden xl:inline ' : ''}whitespace-nowrap text-xs font-semibold tabular-nums`}>{left}</span>}
      </button>
      {open && (
        <PortalMenu triggerRef={trigger} onClose={close} label="Sleep timer" widthClass="w-56" keyboard>
          <div className="p-1">
            <p className="px-3 pb-1 pt-2 text-xs text-text-secondary">
              {mode === 'time'
                ? `Music stops in ${left}`
                : mode === 'track'
                  ? 'Music stops when this song ends'
                  : 'Stop the music after'}
            </p>
            {mode !== 'off' && <MenuItem icon="x" onSelect={pick(cancelSleepTimer)}>Turn off timer</MenuItem>}
            {SLEEP_MINUTES.map((m) => (
              <MenuItem key={m} onSelect={pick(() => startSleepTimer(m))}>{m === 60 ? '1 hour' : `${m} minutes`}</MenuItem>
            ))}
            {!remoteName && (
              <MenuItem checked={mode === 'track'} onSelect={pick(sleepAtEndOfSong)}>End of this song</MenuItem>
            )}
            {remoteName && (
              <p className="px-3 pb-2 pt-1 text-xs text-text-muted">
                Keep this page open. It tells {remoteName} to stop.
              </p>
            )}
          </div>
        </PortalMenu>
      )}
    </>
  )
}

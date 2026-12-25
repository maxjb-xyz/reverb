import { useEffect, useRef, useState } from 'react'
import { useRemoteDeviceName } from '../lib/playbackSession'
import { useSleepTimer } from '../lib/sleepTimer'
import { Icon } from './ui/Icon'

const MINUTES = [5, 15, 30, 45, 60, 120]

/** Minutes left, ticking while a timer runs. */
function useMinutesLeft(): number | null {
  const endsAt = useSleepTimer((s) => s.endsAt)
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    if (endsAt === null) return
    const t = setInterval(() => setNow(Date.now()), 5000)
    return () => clearInterval(t)
  }, [endsAt])
  return endsAt === null ? null : Math.max(1, Math.ceil((endsAt - now) / 60_000))
}

/** Moon button that stops the music after a while, or after this song. */
export function SleepTimerMenu({ size = 'sm' }: { size?: 'sm' | 'md' }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  const { endOfSong, startMinutes, startEndOfSong, cancel } = useSleepTimer()
  const left = useMinutesLeft()
  const remote = useRemoteDeviceName()
  const on = left !== null || endOfSong

  useEffect(() => {
    if (!open) return
    ref.current?.querySelector<HTMLElement>('[role="menuitem"]')?.focus()
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.stopPropagation()
      setOpen(false)
    }
    document.addEventListener('keydown', onKey, true)
    return () => document.removeEventListener('keydown', onKey, true)
  }, [open])

  const pick = (fn: () => void) => () => {
    fn()
    setOpen(false)
  }
  const item =
    'block w-full rounded-md px-3 py-2 text-left text-sm text-text-primary hover:bg-raised-hover focus-visible:bg-raised-hover focus-visible:outline-none'
  const label = left !== null ? `Sleep timer: ${left} min left` : endOfSong ? 'Sleep timer: stops after this song' : 'Sleep timer'

  return (
    <div className="relative flex-none">
      <button
        type="button"
        aria-label={label}
        title={label}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className={[
          'relative inline-grid place-items-center rounded-full transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
          on ? 'text-accent' : 'text-text-secondary hover:text-text-primary',
          size === 'sm' ? 'h-7 w-7 text-base' : 'h-11 w-11 text-xl',
        ].join(' ')}
      >
        <Icon name="moon" />
        {left !== null && <span className="absolute -bottom-1 text-[9px] font-bold leading-none tabular-nums">{left}m</span>}
      </button>
      {open && (
        <>
          <div className="fixed inset-0 z-40" aria-hidden="true" onClick={() => setOpen(false)} />
          <div
            ref={ref}
            role="menu"
            aria-label="Sleep timer"
            className="absolute bottom-full right-0 z-50 mb-2 w-52 rounded-lg border border-border-subtle bg-raised p-1 shadow-pop max-md:left-1/2 max-md:right-auto max-md:-translate-x-1/2"
          >
            <div className="px-3 pb-1 pt-2 text-xs font-semibold text-text-secondary">Stop the music in</div>
            {MINUTES.map((m) => (
              <button key={m} type="button" role="menuitem" className={item} onClick={pick(() => startMinutes(m))}>
                {m < 60 ? `${m} minutes` : m === 60 ? '1 hour' : `${m / 60} hours`}
              </button>
            ))}
            {!remote && (
              <button type="button" role="menuitem" className={item} onClick={pick(startEndOfSong)}>
                After this song
              </button>
            )}
            {on && (
              <button type="button" role="menuitem" className={`${item} text-accent`} onClick={pick(cancel)}>
                Turn off timer
              </button>
            )}
          </div>
        </>
      )}
    </div>
  )
}

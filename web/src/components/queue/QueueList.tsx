import { useRef, useState } from 'react'
import { usePlayer } from '../../lib/playerStore'
import { trackCoverUrl } from '../../lib/libraryApi'
import { openTrackMenu } from '../../lib/trackMenuStore'
import type { QueueTrack } from '../../lib/playQueue'
import { Cover } from '../ui/Cover'
import { Equalizer } from '../ui/Equalizer'
import { Icon } from '../ui/Icon'

/** Upcoming songs drawn at first; more on request, so a long queue stays quick. */
const PAGE = 100

interface Drag {
  /** Height of the dragged row: how far the others move to make room. */
  height: number
  from: number
  to: number
  dy: number
}

/**
 * The whole queue: the current song, then what the listener queued, then the
 * rest of the album, playlist or station. Rows can be dragged by the grip,
 * played, or removed.
 */
export function QueueList() {
  const queue = usePlayer((s) => s.queue) as QueueTrack[]
  const index = usePlayer((s) => s.index)
  const playing = usePlayer((s) => s.playing)
  const jumpTo = usePlayer((s) => s.jumpTo)
  const removeAt = usePlayer((s) => s.removeAt)
  const moveItem = usePlayer((s) => s.moveItem)
  const clearQueued = usePlayer((s) => s.clearQueued)
  const [shown, setShown] = useState(PAGE)
  const [drag, setDrag] = useState<Drag | null>(null)
  const listRef = useRef<HTMLDivElement>(null)
  const grab = useRef<{ from: number; startY: number; mids: { i: number; mid: number }[]; height: number } | null>(null)

  const current = queue[index]
  const first = index + 1
  const upcoming = queue.slice(first, first + shown)
  const queuedN = queue.slice(first).findIndex((t) => !t.queued)
  const queued = queuedN < 0 ? queue.length - first : queuedN

  if (!current) return <p className="p-4 text-sm text-text-secondary">Nothing is playing. Pick something and it shows up here.</p>

  function onGrab(e: React.PointerEvent, i: number) {
    if (e.button !== 0) return
    const rows = Array.from(listRef.current?.querySelectorAll<HTMLElement>('[data-queue-row]') ?? [])
    const mids = rows.map((el) => {
      const r = el.getBoundingClientRect()
      return { i: Number(el.dataset.queueRow), mid: r.top + r.height / 2, height: r.height }
    })
    const own = mids.find((m) => m.i === i)
    if (!own) return
    e.preventDefault()
    e.currentTarget.setPointerCapture?.(e.pointerId)
    grab.current = { from: i, startY: e.clientY, mids, height: own.height }
    setDrag({ from: i, to: i, dy: 0, height: own.height })
  }

  function onDrag(e: React.PointerEvent) {
    const g = grab.current
    if (!g) return
    const dy = e.clientY - g.startY
    const own = g.mids.find((m) => m.i === g.from)!.mid + dy
    let to = g.from
    for (const m of g.mids) {
      if (m.i < g.from && own < m.mid) {
        to = m.i
        break
      }
      if (m.i > g.from && own > m.mid) to = m.i
    }
    setDrag({ from: g.from, to, dy, height: g.height })
  }

  function onDrop() {
    if (drag && drag.to !== drag.from) moveItem(drag.from, drag.to)
    grab.current = null
    setDrag(null)
  }

  function shift(i: number): number {
    if (!drag) return 0
    if (i === drag.from) return drag.dy
    if (i > drag.from && i <= drag.to) return -drag.height
    if (i < drag.from && i >= drag.to) return drag.height
    return 0
  }

  const row = (t: QueueTrack, i: number) => (
    <div
      key={`${t.id}-${i}`}
      data-queue-row={i}
      data-testid="queue-row"
      onContextMenu={(e) => openTrackMenu(e, { tracks: [t], extra: [{ label: 'Remove from queue', icon: 'x', run: () => removeAt(i) }] })}
      style={drag ? { transform: `translateY(${shift(i)}px)`, transition: drag.from === i ? 'none' : 'transform 150ms' } : undefined}
      className={[
        'group relative flex items-center gap-2 rounded-md py-1.5 pl-1 pr-1.5 hover:bg-white/[.06]',
        drag?.from === i ? 'z-10 bg-raised-hover shadow-pop' : '',
      ].join(' ')}
    >
      <button
        type="button"
        aria-label={`Move ${t.title}. Use the arrow keys, or drag.`}
        onPointerDown={(e) => onGrab(e, i)}
        onPointerMove={onDrag}
        onPointerUp={onDrop}
        onPointerCancel={() => { grab.current = null; setDrag(null) }}
        onKeyDown={(e) => {
          const to = e.key === 'ArrowUp' ? i - 1 : e.key === 'ArrowDown' ? i + 1 : -1
          if (to < first || to >= queue.length) return
          e.preventDefault()
          moveItem(i, to)
          // Follow the song to its new row so it can be moved again.
          requestAnimationFrame(() => listRef.current?.querySelector<HTMLElement>(`[data-queue-row="${to}"] button`)?.focus())
        }}
        className="grid h-9 w-6 flex-none cursor-grab touch-none place-items-center rounded text-text-muted hover:text-text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent active:cursor-grabbing md:opacity-0 md:focus-visible:opacity-100 md:group-hover:opacity-100"
      >
        <Icon name="grip" className="text-base" />
      </button>
      <button
        type="button"
        aria-label={`Play ${t.title}`}
        onClick={() => jumpTo(i)}
        className="flex min-w-0 flex-1 items-center gap-3 rounded text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
      >
        <Cover src={trackCoverUrl(t, 80) || undefined} alt="" size={40} rounded="md" />
        <span className="min-w-0">
          <span className="block truncate text-sm font-semibold text-text-primary">{t.title}</span>
          <span className="block truncate text-xs text-text-secondary">{t.artist}</span>
        </span>
      </button>
      <button
        type="button"
        aria-label={`Remove ${t.title} from the queue`}
        onClick={() => removeAt(i)}
        className="grid h-9 w-8 flex-none place-items-center rounded text-text-muted hover:text-text-primary focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent md:opacity-0 md:group-hover:opacity-100"
      >
        <Icon name="x" className="text-sm" />
      </button>
    </div>
  )

  const heading = 'px-2 pb-1 pt-5 text-sm font-bold text-text-primary'
  return (
    <div ref={listRef} data-testid="queue-list">
      <h3 className="px-2 pb-1 pt-1 text-sm font-bold text-text-primary">Now playing</h3>
      <div className="flex items-center gap-3 rounded-md px-2 py-1.5">
        <Cover src={trackCoverUrl(current, 80) || undefined} alt="" size={40} rounded="md" />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-semibold text-accent">{current.title}</span>
          <span className="block truncate text-xs text-text-secondary">{current.artist}</span>
        </span>
        <Equalizer playing={playing} />
      </div>
      {queued > 0 && (
        <>
          <div className="flex items-end justify-between">
            <h3 className={heading}>Next in queue</h3>
            <button
              type="button"
              onClick={clearQueued}
              className="rounded px-2 pb-1 text-xs font-semibold text-text-secondary hover:text-text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
            >
              Clear queue
            </button>
          </div>
          {upcoming.slice(0, queued).map((t, k) => row(t, first + k))}
        </>
      )}
      {upcoming.length > queued && (
        <>
          <h3 className={heading}>Next up</h3>
          {upcoming.slice(queued).map((t, k) => row(t, first + queued + k))}
        </>
      )}
      {upcoming.length === 0 && <p className="px-2 pt-5 text-sm text-text-secondary">Nothing after this song.</p>}
      {queue.length - first > shown && (
        <button
          type="button"
          onClick={() => setShown((n) => n + PAGE)}
          className="mt-2 w-full rounded-md py-2 text-sm font-semibold text-text-secondary hover:text-text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
        >
          Show more ({queue.length - first - shown})
        </button>
      )}
    </div>
  )
}

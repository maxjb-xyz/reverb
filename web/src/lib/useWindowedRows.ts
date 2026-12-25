import { useLayoutEffect, useRef, useState } from 'react'

/** Rows drawn beyond each edge of the screen. */
const OVERSCAN = 12
/** Used before the page has been measured, and where there is no layout. */
const FALLBACK_ROWS = 30

/**
 * Which rows of a long, equal-height list are on screen. Put `ref` on an
 * element of height count × rowHeight inside the app's scrolling <main>.
 */
export function useWindowedRows(count: number, rowHeight: number) {
  const ref = useRef<HTMLDivElement>(null)
  const [range, setRange] = useState({ start: 0, end: FALLBACK_ROWS })

  useLayoutEffect(() => {
    const el = ref.current
    const scroller = el?.closest('main')
    if (!el || !scroller) return
    let frame = 0
    const measure = () => {
      frame = 0
      const view = scroller.getBoundingClientRect()
      if (view.height === 0) return
      const above = view.top - el.getBoundingClientRect().top
      const start = Math.max(0, Math.floor(above / rowHeight) - OVERSCAN)
      const end = Math.max(0, Math.ceil((above + view.height) / rowHeight) + OVERSCAN)
      setRange((r) => (r.start === start && r.end === end ? r : { start, end }))
    }
    const soon = () => { frame ||= requestAnimationFrame(measure) }
    measure()
    scroller.addEventListener('scroll', soon, { passive: true })
    window.addEventListener('resize', soon)
    return () => {
      cancelAnimationFrame(frame)
      scroller.removeEventListener('scroll', soon)
      window.removeEventListener('resize', soon)
    }
  }, [rowHeight, count])

  const start = Math.min(range.start, count)
  return { ref, start, end: Math.min(count, Math.max(start, range.end)) }
}

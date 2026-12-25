import { useEffect, useRef, useState, type ReactNode } from 'react'

const STEP = 60

/** Draws a long grid a screenful at a time, adding more as the end comes into view. */
export function ShowMoreOnScroll<T>({ items, resetKey, children }: { items: T[]; resetKey: string; children: (shown: T[]) => ReactNode }) {
  const [state, setState] = useState({ key: resetKey, n: STEP })
  const n = state.key === resetKey ? state.n : STEP
  const end = useRef<HTMLDivElement>(null)
  const more = n < items.length

  useEffect(() => {
    if (!more || !end.current || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(
      ([e]) => { if (e.isIntersecting) setState({ key: resetKey, n: n + STEP }) },
      { root: end.current.closest('main'), rootMargin: '1200px' },
    )
    io.observe(end.current)
    return () => io.disconnect()
  }, [more, n, resetKey])

  return (
    <>
      {children(typeof IntersectionObserver === 'undefined' ? items : items.slice(0, n))}
      {more && <div ref={end} className="h-px" />}
    </>
  )
}

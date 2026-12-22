import { useLayoutEffect, useRef, type RefObject } from 'react'

const MAX_POSITIONS = 100
// How long a page may take to grow back to the height it had.
const GIVE_UP_MS = 3000

/** Where each history entry was scrolled to, by location key. */
const positions = new Map<string, number>()

function save(key: string, top: number) {
  positions.delete(key)
  positions.set(key, top)
  if (positions.size > MAX_POSITIONS) positions.delete(positions.keys().next().value!)
}

/**
 * Scroll back to where a page was left when the user returns to it with
 * back or forward. The page may still be loading, so this keeps trying until
 * it is tall enough, the user scrolls, or a few seconds pass.
 */
export function useScrollMemory(ref: RefObject<HTMLElement | null>, key: string, returning: boolean): void {
  const restoring = useRef(false)

  useLayoutEffect(() => {
    const el = ref.current
    const target = returning ? positions.get(key) : undefined
    if (!el || !target) return
    restoring.current = true
    let frame = 0
    const started = Date.now()
    const stop = () => {
      cancelAnimationFrame(frame)
      restoring.current = false
      for (const ev of ['wheel', 'touchstart', 'keydown', 'pointerdown']) el.removeEventListener(ev, stop)
    }
    const step = () => {
      el.scrollTop = target
      if (Math.abs(el.scrollTop - target) <= 1 || Date.now() - started > GIVE_UP_MS) stop()
      else frame = requestAnimationFrame(step)
    }
    for (const ev of ['wheel', 'touchstart', 'keydown', 'pointerdown']) el.addEventListener(ev, stop, { passive: true })
    step()
    return stop
  }, [ref, key, returning])

  // A layout effect, so a page that shrinks as it leaves isn't saved as scrolled.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const onScroll = () => {
      if (!restoring.current) save(key, el.scrollTop)
    }
    el.addEventListener('scroll', onScroll, { passive: true })
    return () => el.removeEventListener('scroll', onScroll)
  }, [ref, key])
}

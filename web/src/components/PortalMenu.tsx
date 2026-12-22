import { useEffect, useLayoutEffect, useRef, type ReactNode } from 'react'
import { createPortal } from 'react-dom'

interface PortalMenuProps {
  /** The trigger element whose bounding rect anchors the menu. */
  triggerRef: React.RefObject<HTMLElement | null>
  onClose: () => void
  /** aria-label for the menu panel. */
  label: string
  children: ReactNode
  /** Width class for the panel, e.g. "w-48" or "w-72". Defaults to "w-48". */
  widthClass?: string
  /**
   * Full menu keyboard support: focus the first item on open, move with the
   * arrow keys, Home and End, keep Tab inside, and give focus back on close.
   */
  keyboard?: boolean
}

const EDGE = 8
const ITEMS = '[role^="menuitem"]:not([disabled])'
const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled])'

/**
 * PortalMenu — renders a dropdown panel via a React portal to document.body so
 * it escapes any `overflow-auto` scroll-container ancestor (e.g. AppShell's
 * <main>). Position is computed from the trigger's `getBoundingClientRect()`
 * on mount; the menu opens upward when there is more room above. It closes on
 * Esc or a backdrop click.
 */
export function PortalMenu({
  triggerRef,
  onClose,
  label,
  children,
  widthClass = 'w-48',
  keyboard = false,
}: PortalMenuProps) {
  const menuRef = useRef<HTMLDivElement>(null)

  // Compute fixed position from trigger rect on mount
  // eslint-disable-next-line react-hooks/refs -- intentional: portal position is read once at render time; menu re-mounts on each open
  const rect = triggerRef.current?.getBoundingClientRect()
  const top = rect ? rect.bottom + 4 : 0
  // Align the right edge of the menu with the right edge of the trigger
  const right = rect ? window.innerWidth - rect.right : 0

  // Keep the menu on screen: flip it above the trigger when it does not fit
  // below, and pull it in from the left edge on narrow screens.
  useLayoutEffect(() => {
    const menu = menuRef.current
    const r = triggerRef.current?.getBoundingClientRect()
    if (!menu || !r) return
    const below = window.innerHeight - r.bottom - 4 - EDGE
    const above = r.top - 4 - EDGE
    const up = menu.offsetHeight > below && above > below
    menu.style.top = up ? 'auto' : `${r.bottom + 4}px`
    menu.style.bottom = up ? `${window.innerHeight - r.top + 4}px` : 'auto'
    menu.style.maxHeight = `${Math.max(120, up ? above : below)}px`
    const maxRight = Math.max(EDGE, window.innerWidth - menu.offsetWidth - EDGE)
    menu.style.right = `${Math.min(Math.max(EDGE, window.innerWidth - r.right), maxRight)}px`
  })

  useEffect(() => {
    if (!keyboard) return
    const trigger = triggerRef.current
    menuRef.current?.querySelector<HTMLElement>(ITEMS)?.focus({ preventScroll: true })
    return () => {
      // The menu is gone: focus fell back to the page, so return it.
      if (document.activeElement && document.activeElement !== document.body) return
      const el = trigger?.matches('button') ? trigger : trigger?.querySelector<HTMLElement>('button')
      el?.focus({ preventScroll: true })
    }
  }, [keyboard, triggerRef])

  function onMenuKey(e: React.KeyboardEvent<HTMLDivElement>) {
    if (!keyboard) return
    const active = document.activeElement as HTMLElement | null
    const move = (selector: string, to: (i: number, n: number) => number) => {
      const list = Array.from(menuRef.current?.querySelectorAll<HTMLElement>(selector) ?? [])
      if (list.length === 0) return
      e.preventDefault()
      const next = to(active ? list.indexOf(active) : -1, list.length)
      list[(next + list.length) % list.length].focus()
    }
    if (e.key === 'Tab') move(FOCUSABLE, (i) => (e.shiftKey ? Math.max(i, 0) - 1 : i + 1))
    // Selects and sliders use the arrow keys themselves.
    else if (active?.matches('select, input')) return
    else if (e.key === 'ArrowDown') move(ITEMS, (i) => i + 1)
    else if (e.key === 'ArrowUp') move(ITEMS, (i) => Math.max(i, 0) - 1)
    else if (e.key === 'Home') move(ITEMS, () => 0)
    else if (e.key === 'End') move(ITEMS, (_, n) => n - 1)
  }

  // Close on Esc
  useEffect(() => {
    function handleKey(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        e.preventDefault()
        onClose()
      }
    }
    document.addEventListener('keydown', handleKey)
    return () => document.removeEventListener('keydown', handleKey)
  }, [onClose])

  // Close on scroll/resize so the menu doesn't drift
  useEffect(() => {
    function handleScrollResize(e: Event) {
      if (e.target instanceof Node && menuRef.current?.contains(e.target)) return
      onClose()
    }
    window.addEventListener('scroll', handleScrollResize, { capture: true, passive: true })
    window.addEventListener('resize', handleScrollResize, { passive: true })
    return () => {
      window.removeEventListener('scroll', handleScrollResize, { capture: true })
      window.removeEventListener('resize', handleScrollResize)
    }
  }, [onClose])

  return createPortal(
    <>
      {/* Backdrop — click closes */}
      <div
        className="fixed inset-0 z-40"
        aria-hidden="true"
        onClick={onClose}
      />
      {/* Menu panel */}
      <div
        ref={menuRef}
        role="menu"
        aria-label={label}
        style={{ top, right }}
        onKeyDown={onMenuKey}
        className={`fixed z-50 overflow-y-auto ${widthClass} origin-top-right animate-menu-in rounded-xl border border-white/[.06] bg-raised/95 backdrop-blur-xl shadow-pop`}
      >
        {children}
      </div>
    </>,
    document.body,
  )
}

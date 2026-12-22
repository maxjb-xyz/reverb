import { useCallback, useEffect, useRef, useState } from 'react'
import { MenuItem } from '../MenuItem'
import { PortalMenu } from '../PortalMenu'
import { Icon } from '../ui/Icon'

interface Props {
  title: string
  /** Left out for the first song. */
  onUp?: () => void
  /** Left out for the last song. */
  onDown?: () => void
}

/**
 * The grip of a playlist row. Dragging the row works with a mouse only, so the
 * grip also opens a menu to move the song by touch or keyboard.
 */
export function MoveHandle({ title, onUp, onDown }: Props) {
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLSpanElement>(null)
  const close = useCallback(() => setOpen(false), [])

  useEffect(() => {
    if (!open) return
    const el = trigger.current
    return () => el?.focus({ preventScroll: true })
  }, [open])

  const pick = (move?: () => void) => () => {
    close()
    move?.()
  }

  return (
    <>
      {/* Not a <button>: Firefox does not start a drag from one. */}
      <span
        ref={trigger}
        role="button"
        tabIndex={0}
        aria-label={`Move ${title}, or drag to reorder`}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        onKeyDown={(e) => {
          if (e.key !== 'Enter' && e.key !== ' ') return
          e.preventDefault()
          setOpen(true)
        }}
        className={[
          'flex h-9 flex-none cursor-grab items-center rounded px-1 text-text-muted transition-opacity active:cursor-grabbing',
          // Touch has no hover, so the grip stays visible below md.
          open ? '' : 'md:opacity-0 md:group-hover:opacity-100',
          'focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
        ].join(' ')}
      >
        <Icon name="grip" className="text-base" />
      </span>
      {open && (
        <PortalMenu triggerRef={trigger} onClose={close} label={`Move ${title}`} widthClass="w-44" keyboard>
          <div className="p-1">
            <MenuItem icon="up" disabled={!onUp} onSelect={pick(onUp)}>Move up</MenuItem>
            <MenuItem icon="down" disabled={!onDown} onSelect={pick(onDown)}>Move down</MenuItem>
          </div>
        </PortalMenu>
      )}
    </>
  )
}

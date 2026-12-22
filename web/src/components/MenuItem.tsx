import type { ReactNode } from 'react'
import { Icon } from './ui/Icon'
import type { IconName } from './ui/Icon'

interface MenuItemProps {
  icon?: IconName
  onSelect: () => void
  children: ReactNode
  disabled?: boolean
  /** For a choice in a list: whether it is the current one. */
  checked?: boolean
}

/** One row of a PortalMenu. */
export function MenuItem({ icon, onSelect, children, disabled, checked }: MenuItemProps) {
  return (
    <button
      type="button"
      role={checked === undefined ? 'menuitem' : 'menuitemradio'}
      aria-checked={checked}
      disabled={disabled}
      onClick={onSelect}
      className={[
        'flex w-full items-center gap-3 rounded-lg px-3 py-2.5 text-left text-sm',
        'hover:bg-raised-hover focus-visible:bg-raised-hover focus-visible:outline-none',
        'focus-visible:ring-2 focus-visible:ring-accent disabled:cursor-not-allowed disabled:opacity-40',
        checked ? 'text-accent' : 'text-text-primary',
      ].join(' ')}
    >
      {icon && <Icon name={icon} className="flex-none text-base text-text-secondary" />}
      <span className="min-w-0 flex-1">{children}</span>
    </button>
  )
}

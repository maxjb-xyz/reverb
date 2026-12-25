import { Icon } from './Icon'

/** The Liked Songs picture. Pass a pixel size, or let it fill its container. */
export function LikedCover({ size, className = '' }: { size?: number; className?: string }) {
  return (
    <div
      aria-hidden="true"
      style={size ? { width: size, height: size } : undefined}
      className={`grid flex-none place-items-center rounded-md bg-gradient-to-br from-accent to-raised text-on-accent ${size ? '' : 'aspect-square w-full'} ${className}`}
    >
      <Icon name="heart" className="h-2/5 w-2/5" />
    </div>
  )
}

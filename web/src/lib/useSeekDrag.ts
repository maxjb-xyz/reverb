import { useRef, useState } from 'react'

/**
 * Tap or drag on a seek bar. While dragging, `previewMs` is where the thumb is
 * and playback carries on; letting go seeks there once.
 */
export function useSeekDrag(durationMs: number, seekMs: (ms: number) => void) {
  const [previewMs, setPreviewMs] = useState<number | null>(null)
  const dragging = useRef(false)
  const handled = useRef(false)

  const at = (e: { clientX: number; currentTarget: Element }): number | null => {
    const r = e.currentTarget.getBoundingClientRect()
    if (durationMs <= 0 || r.width <= 0) return null
    return Math.max(0, Math.min(1, (e.clientX - r.left) / r.width)) * durationMs
  }

  const stop = () => {
    dragging.current = false
    setPreviewMs(null)
  }

  return {
    previewMs,
    handlers: {
      onPointerDown: (e: React.PointerEvent) => {
        handled.current = false
        if (e.button !== 0) return
        const ms = at(e)
        if (ms === null) return
        dragging.current = true
        e.currentTarget.setPointerCapture?.(e.pointerId)
        setPreviewMs(ms)
      },
      onPointerMove: (e: React.PointerEvent) => {
        if (dragging.current) setPreviewMs(at(e))
      },
      onPointerUp: (e: React.PointerEvent) => {
        if (!dragging.current) return
        const ms = at(e)
        stop()
        handled.current = true
        if (ms !== null) seekMs(ms)
      },
      onPointerCancel: stop,
      // Assistive tech clicks without a pointer; after a drag the browser's own
      // click must not seek a second time.
      onClick: (e: React.MouseEvent) => {
        if (handled.current) {
          handled.current = false
          return
        }
        const ms = at(e)
        if (ms !== null) seekMs(ms)
      },
    },
  }
}

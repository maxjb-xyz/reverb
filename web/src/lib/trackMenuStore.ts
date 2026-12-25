import { create } from 'zustand'
import type { IconName } from '../components/ui/Icon'
import type { Track } from './types'

export interface TrackMenuItem {
  label: string
  icon: IconName
  run(): void
}

export interface TrackMenuRequest {
  /** One song, or a whole album or playlist. */
  tracks: Track[]
  /** Heading; the song's title when there is only one. */
  title?: string
  /** Where to open, in viewport pixels. */
  x: number
  y: number
  /** Extra entries for where the song is shown, e.g. "Remove from playlist". */
  extra?: TrackMenuItem[]
  /** Routes that replace the song's library artist and album pages. */
  artistTo?: string
  albumTo?: string
}

interface TrackMenuStore {
  open: TrackMenuRequest | null
  show(req: TrackMenuRequest): void
  close(): void
}

/** The one song menu, drawn by TrackMenuHost in the app shell. */
export const useTrackMenu = create<TrackMenuStore>((set) => ({
  open: null,
  show: (open) => set({ open }),
  close: () => set({ open: null }),
}))

type MenuEvent = Pick<React.MouseEvent, 'preventDefault' | 'stopPropagation' | 'clientX' | 'clientY' | 'currentTarget' | 'type'>

/** Open the song menu from a right-click (at the pointer) or a "⋯" button (under it). */
export function openTrackMenu(e: MenuEvent, req: Omit<TrackMenuRequest, 'x' | 'y'>): void {
  e.preventDefault()
  e.stopPropagation()
  if (req.tracks.length === 0) return
  let { clientX: x, clientY: y } = e
  if (e.type !== 'contextmenu') {
    const r = e.currentTarget.getBoundingClientRect()
    x = r.right
    y = r.bottom + 4
  }
  useTrackMenu.getState().show({ ...req, x, y })
}

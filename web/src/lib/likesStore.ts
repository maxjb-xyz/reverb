import { create } from 'zustand'
import { api } from './api'
import { useToastStore } from './toastStore'
import type { Track } from './types'

/** A song in Liked Songs. */
export interface LikedTrack extends Track {
  /** The song's stable id: some lists play songs by it instead of `id`. */
  catalogId?: string
  /** Unix seconds. */
  likedAt: number
  /** The song has left the library, so it can't be played. */
  missing?: boolean
}

interface LikesStore {
  /** Newest first; null until first loaded. */
  tracks: LikedTrack[] | null
  /** Every id a liked song goes by. */
  ids: ReadonlySet<string>
  error: boolean
  load(): Promise<void>
  /** Like or unlike songs. Shows at once and is taken back if it can't be saved. */
  setLiked(tracks: Track[], liked: boolean): Promise<void>
  reset(): void
}

function idsOf(tracks: LikedTrack[]): Set<string> {
  const ids = new Set<string>()
  for (const t of tracks) {
    ids.add(t.id)
    if (t.catalogId) ids.add(t.catalogId)
  }
  return ids
}

// Bumped by every local change, so a list fetched before the change can't
// undo it on screen.
let version = 0

export const useLikes = create<LikesStore>((set, get) => ({
  tracks: null,
  ids: new Set(),
  error: false,

  load: async () => {
    const at = version
    try {
      const res = await api.get<{ tracks: LikedTrack[] }>('/likes')
      if (at !== version) return
      set({ tracks: res.tracks, ids: idsOf(res.tracks), error: false })
    } catch {
      if (at === version) set({ error: true })
    }
  },

  setLiked: async (tracks, liked) => {
    const before = get()
    const change = tracks.filter((t) => t.id && before.ids.has(t.id) !== liked)
    if (change.length === 0) return
    version++
    const now = Math.floor(Date.now() / 1000)
    const changed = new Set(change.map((t) => t.id))
    const list = before.tracks ?? []
    const next = liked
      ? [...change.map((t): LikedTrack => ({ ...t, likedAt: now })), ...list]
      : list.filter((t) => !changed.has(t.id) && !(t.catalogId && changed.has(t.catalogId)))
    // An unloaded list stays unloaded: only the hearts know about the change.
    const ids = new Set(before.tracks ? idsOf(next) : before.ids)
    for (const id of changed) {
      if (liked) ids.add(id)
      else ids.delete(id)
    }
    set({ tracks: before.tracks ? next : null, ids })
    const push = useToastStore.getState().push
    try {
      if (liked) await api.put('/likes', { tracks: change })
      else for (const t of change) await api.del(`/likes/${encodeURIComponent(t.id)}`)
      const what = change.length === 1 ? '' : `${change.length} songs `
      push(liked ? `Added ${what}to Liked Songs` : `Removed ${what}from Liked Songs`, 'success')
    } catch {
      push(liked ? "Couldn't like that. Try again." : "Couldn't remove that. Try again.", 'error')
      version++
      set({ tracks: before.tracks, ids: before.ids })
    }
  },

  reset: () => {
    version++
    set({ tracks: null, ids: new Set(), error: false })
  },
}))

/** Whether a song is liked; re-renders only when that changes. */
export function useIsLiked(id: string | undefined): boolean {
  return useLikes((s) => !!id && s.ids.has(id))
}

export function toggleLike(track: Track): Promise<void> {
  const s = useLikes.getState()
  return s.setLiked([track], !s.ids.has(track.id))
}

/** Load the signed-in user's likes and pick up ones made on other devices. */
export function startLikes(): () => void {
  const load = () => void useLikes.getState().load()
  const onVisible = () => {
    if (document.visibilityState === 'visible') load()
  }
  load()
  document.addEventListener('visibilitychange', onVisible)
  window.addEventListener('online', load)
  return () => {
    document.removeEventListener('visibilitychange', onVisible)
    window.removeEventListener('online', load)
    useLikes.getState().reset()
  }
}

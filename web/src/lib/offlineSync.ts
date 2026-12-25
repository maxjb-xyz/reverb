import { api } from './api'
import { useLibraryRevision } from './libraryRevisionStore'
import { useLikes } from './likesStore'
import { useOffline, type OfflineList } from './offlineStore'
import type { AlbumDetail, SyncedPlaylistDetail, Track } from './types'

const owned = (tracks: { libraryTrack?: Track }[]): Track[] => tracks.flatMap((t) => (t.libraryTrack ? [t.libraryTrack] : []))

/** The songs a saved album or playlist holds now, from the same address its page uses. */
async function current(list: OfflineList): Promise<{ name: string; tracks: Track[] } | null> {
  const id = encodeURIComponent(list.key.slice(list.key.indexOf(':') + 1))
  if (list.key.startsWith('album:')) {
    const a = await api.get<AlbumDetail>(`/album/library/${id}`)
    return { name: a.name, tracks: owned(a.tracks) }
  }
  if (list.key.startsWith('playlist:')) {
    const p = await api.get<SyncedPlaylistDetail>(`/playlists/${id}`)
    return { name: p.name, tracks: owned(p.tracks) }
  }
  return null
}

const same = (a: string[], b: string[]) => a.length === b.length && a.every((id, i) => id === b[i])

function update(list: OfflineList, name: string, tracks: Track[]) {
  // Dropped by the user while the answer was on its way.
  const now = useOffline.getState().lists[list.key]
  if (!now) return
  const ids = [...new Set(tracks.map((t) => t.id).filter(Boolean))]
  if (now.name === name && same(now.trackIds, ids)) return
  useOffline.getState().saveList({ key: list.key, name, coverArtId: list.coverArtId }, tracks)
}

function syncLikes() {
  const list = useOffline.getState().lists.likes
  const tracks = useLikes.getState().tracks
  if (list && tracks) update(list, list.name, tracks.filter((t) => !t.missing))
}

async function syncLists() {
  for (const list of Object.values(useOffline.getState().lists)) {
    if (list.key === 'likes') continue
    try {
      const now = await current(list)
      if (now) update(list, now.name, now.tracks)
    } catch {
      // Offline, or it was deleted: what is saved stays until the user removes it.
    }
  }
}

/** Keep saved lists the same as the originals: new songs come in, removed ones go. */
export function startOfflineSync(): () => void {
  const run = () => void syncLists()
  syncLikes()
  run()
  const stops = [
    useLikes.subscribe((s, p) => {
      if (s.tracks !== p.tracks) syncLikes()
    }),
    useLibraryRevision.subscribe(run),
  ]
  window.addEventListener('online', run)
  return () => {
    stops.forEach((stop) => stop())
    window.removeEventListener('online', run)
  }
}

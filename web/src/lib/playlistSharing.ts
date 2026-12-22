import type { SyncedPlaylist } from './types'

/** Whether someone else shared this playlist with the user. */
export function isSharedWithMe(p: Pick<SyncedPlaylist, 'role'>): boolean {
  return p.role === 'viewer' || p.role === 'collaborator'
}

/** The owner's name, on playlists that are not the user's own. */
export function sharedBy(p: Pick<SyncedPlaylist, 'role' | 'ownerName'>): string | undefined {
  return p.role === 'owner' ? undefined : p.ownerName || undefined
}

// Music saved on this device. The audio sits in the browser's Cache Storage and
// is served by the service worker (sw/sw.js) under /offline/audio/<id>, with
// seeking. This module keeps the index: which lists the user saved, what songs
// they hold, and which of those have been fetched.

import { create } from 'zustand'
import { coverUrl } from './libraryApi'
import { usePlaybackPrefs } from './playbackPrefs'
import { qualityUrl } from './streamQuality'
import type { Track } from './types'

export const AUDIO_CACHE = 'reverb-audio'
export const COVER_CACHE = 'reverb-covers'
const AUDIO_PATH = '/offline/audio/'
const KEY_PREFIX = 'reverb.offline.v1:'
const PARALLEL = 2
const SAVE_EVERY_MS = 1000
const MAX_TRIES = 3

/** A list saved for offline: Liked Songs ("likes"), "album:<id>" or "playlist:<id>". */
export interface OfflineList {
  key: string
  name: string
  /** Library cover id; playlists with their own picture leave it out. */
  coverArtId?: string
  trackIds: string[]
}

interface Index {
  lists: Record<string, OfflineList>
  tracks: Record<string, Track>
  /** Bytes on disk of each fetched song. */
  saved: Record<string, number>
}

export type OfflineProblem = 'full' | 'failed' | null

interface OfflineStore extends Index {
  /** Whether this browser can keep music at all (needs HTTPS or localhost). */
  supported: boolean
  /** Songs being fetched right now. */
  active: ReadonlySet<string>
  /** Why fetching stopped, until the user tries again. */
  problem: OfflineProblem
  /** Save a list, or bring a saved one up to date with these songs. */
  saveList(list: { key: string; name: string; coverArtId?: string }, tracks: Track[]): void
  removeList(key: string): Promise<void>
  clear(): Promise<void>
  /** Try again after a problem. */
  resume(): void
}

const EMPTY: Index = { lists: {}, tracks: {}, saved: {} }

export function offlineSupported(): boolean {
  return (
    typeof navigator !== 'undefined' &&
    'serviceWorker' in navigator &&
    typeof caches !== 'undefined' &&
    (typeof isSecureContext === 'undefined' || isSecureContext)
  )
}

let userId = ''
let generation = 0 // bumped when the index is replaced, so stale fetches stop
let writeTimer: ReturnType<typeof setTimeout> | null = null
const tries = new Map<string, number>()

function write() {
  if (writeTimer) clearTimeout(writeTimer)
  writeTimer = null
  if (!userId) return
  const { lists, tracks, saved } = useOffline.getState()
  try {
    localStorage.setItem(KEY_PREFIX + userId, JSON.stringify({ lists, tracks, saved }))
  } catch {
    useOffline.setState({ problem: 'full' })
  }
}

function writeSoon() {
  writeTimer ??= setTimeout(write, SAVE_EVERY_MS)
}

function read(id: string): Index {
  try {
    const v = JSON.parse(localStorage.getItem(KEY_PREFIX + id) ?? 'null') as Partial<Index> | null
    if (v && v.lists && v.tracks && v.saved) return { lists: v.lists, tracks: v.tracks, saved: v.saved }
  } catch {
    // unreadable or blocked storage: start empty
  }
  return EMPTY
}

/** The songs still to fetch, in the order the lists were saved. */
export function pendingIds(s: Pick<OfflineStore, 'lists' | 'saved'>): string[] {
  const out = new Set<string>()
  for (const l of Object.values(s.lists)) for (const id of l.trackIds) if (s.saved[id] === undefined) out.add(id)
  return [...out]
}

const isQuota = (e: unknown) => e instanceof DOMException && e.name === 'QuotaExceededError'

async function fetchSong(track: Track): Promise<number> {
  const audio = await caches.open(AUDIO_CACHE)
  const path = AUDIO_PATH + encodeURIComponent(track.id)
  // Fetched before but not noted down (the tab was closed in between).
  const had = await audio.match(path)
  if (had) return Number(had.headers.get('Content-Length')) || (await had.blob()).size
  const res = await fetch(qualityUrl(track, usePlaybackPrefs.getState().offlineQuality), { credentials: 'include' })
  if (!res.ok) throw new Error(`stream ${res.status}`)
  const blob = await res.blob()
  if (blob.size === 0) throw new Error('empty stream')
  await audio.put(
    path,
    new Response(blob, {
      headers: { 'Content-Type': res.headers.get('Content-Type') ?? 'audio/mpeg', 'Content-Length': String(blob.size) },
    }),
  )
  // The cover is a nicety; the song counts as saved without it.
  const cover = track.albumId || track.coverArtId
  if (cover) {
    try {
      const covers = await caches.open(COVER_CACHE)
      const url = coverUrl(cover, 300)
      if (!(await covers.match(url))) {
        const c = await fetch(url, { credentials: 'include' })
        if (c.ok) await covers.put(url, c)
      }
    } catch {
      /* shown as a placeholder offline */
    }
  }
  return blob.size
}

function pump() {
  const s = useOffline.getState()
  if (!s.supported || s.problem || !userId) return
  if (typeof navigator !== 'undefined' && navigator.onLine === false) return
  const gen = generation
  const next = pendingIds(s).filter((id) => !s.active.has(id) && (tries.get(id) ?? 0) < MAX_TRIES)
  const room = PARALLEL - s.active.size
  if (next.length === 0) {
    if (s.active.size === 0 && pendingIds(s).length > 0) useOffline.setState({ problem: 'failed' })
    return
  }
  for (const id of next.slice(0, Math.max(0, room))) {
    useOffline.setState((st) => ({ active: new Set(st.active).add(id) }))
    fetchSong(s.tracks[id])
      .then(
        (bytes) => {
          if (gen !== generation) return
          // Dropped from its list while it was coming in.
          const wanted = Object.values(useOffline.getState().lists).some((l) => l.trackIds.includes(id))
          if (!wanted) return void deleteAudio([id])
          useOffline.setState((st) => ({ saved: { ...st.saved, [id]: bytes } }))
          writeSoon()
        },
        (e: unknown) => {
          if (gen !== generation) return
          if (isQuota(e)) useOffline.setState({ problem: 'full' })
          else if (navigator.onLine !== false) tries.set(id, (tries.get(id) ?? 0) + 1)
        },
      )
      .then(() => {
        useOffline.setState((st) => {
          const active = new Set(st.active)
          active.delete(id)
          return { active }
        })
        pump()
      })
  }
}

async function deleteAudio(ids: string[]) {
  if (typeof caches === 'undefined' || ids.length === 0) return
  const audio = await caches.open(AUDIO_CACHE)
  await Promise.all(ids.map((id) => audio.delete(AUDIO_PATH + encodeURIComponent(id))))
}

/** Forget songs no saved list holds any more; returns the ones that were on disk. */
function prune(ix: Index): { index: Index; dropped: string[] } {
  const keep = new Set(Object.values(ix.lists).flatMap((l) => l.trackIds))
  const only = <T>(m: Record<string, T>) => Object.fromEntries(Object.entries(m).filter(([id]) => keep.has(id)))
  return {
    index: { lists: ix.lists, tracks: only(ix.tracks), saved: only(ix.saved) },
    dropped: Object.keys(ix.saved).filter((id) => !keep.has(id)),
  }
}

export const useOffline = create<OfflineStore>((set, get) => ({
  ...EMPTY,
  supported: offlineSupported(),
  active: new Set(),
  problem: null,

  saveList: (list, tracks) => {
    const s = get()
    const playable = tracks.filter((t) => t.id)
    const trackIds = [...new Set(playable.map((t) => t.id))]
    const known = { ...s.tracks }
    for (const t of playable) known[t.id] = t
    const isNew = !s.lists[list.key]
    const { index, dropped } = prune({
      lists: { ...s.lists, [list.key]: { ...list, trackIds } },
      tracks: known,
      saved: s.saved,
    })
    set({ ...index, ...(isNew ? { problem: null } : {}) })
    if (isNew) {
      tries.clear()
      // Ask the browser not to clear it under storage pressure.
      void navigator.storage?.persist?.().catch(() => false)
    }
    write()
    void deleteAudio(dropped)
    pump()
  },

  removeList: async (key) => {
    const s = get()
    const lists = { ...s.lists }
    delete lists[key]
    const { index, dropped } = prune({ lists, tracks: s.tracks, saved: s.saved })
    set({ ...index, problem: null })
    write()
    await deleteAudio(dropped)
  },

  clear: async () => {
    generation++
    set({ ...EMPTY, active: new Set(), problem: null })
    write()
    if (typeof caches === 'undefined') return
    await Promise.all([caches.delete(AUDIO_CACHE), caches.delete(COVER_CACHE)])
  },

  resume: () => {
    tries.clear()
    set({ problem: null })
    pump()
  },
}))

/** Load a user's saved music and carry on fetching what is missing. */
export function startOffline(id: string): () => void {
  generation++
  userId = id
  tries.clear()
  useOffline.setState({ ...read(id), active: new Set(), problem: null })
  pump()
  const online = () => useOffline.getState().resume()
  window.addEventListener('online', online)
  window.addEventListener('pagehide', write)
  return () => {
    window.removeEventListener('online', online)
    window.removeEventListener('pagehide', write)
    write()
    generation++
    userId = ''
  }
}

/** Where the saved copy of a song plays from, or null to stream it. */
export function offlineUrl(id: string): string | null {
  if (useOffline.getState().saved[id] === undefined) return null
  // Without the service worker nothing answers that address (hard reload).
  if (typeof navigator === 'undefined' || !navigator.serviceWorker?.controller) return null
  return AUDIO_PATH + encodeURIComponent(id)
}

/** How much of a list is on this device. Null when it isn't saved. */
export function useOfflineList(key: string): { total: number; saved: number } | null {
  const list = useOffline((s) => s.lists[key])
  const saved = useOffline((s) => {
    const l = s.lists[key]
    return l ? l.trackIds.reduce((n, id) => (s.saved[id] === undefined ? n : n + 1), 0) : 0
  })
  return list ? { total: list.trackIds.length, saved } : null
}

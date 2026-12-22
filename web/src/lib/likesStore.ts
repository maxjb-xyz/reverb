import { useEffect } from 'react'
import { create } from 'zustand'
import { deleteLike, lookupLikes, MAX_LOOKUP, putLike } from './likesApi'
import type { Like, LikeRef, LikesChangedEvent } from './likesApi'
import { useToastStore } from './toastStore'

// What the user likes, for every heart on screen. Hearts ask through
// `useLiked`; the questions of one moment go out as one lookup request.

/** Names a ref in this store. */
export function refKey(ref: LikeRef): string {
  if (ref.libraryId) return `${ref.kind}:library:${ref.libraryId}`
  if (ref.source && ref.externalId) return `${ref.kind}:${ref.source}:${ref.externalId}`
  return `${ref.kind}:name:${ref.title}|${ref.artist ?? ''}`
}

interface LikesStore {
  /** Like key when liked, null when not, absent when not known yet. An empty
   *  key is a like the server has not confirmed. */
  liked: Record<string, string | null>
}

export const useLikes = create<LikesStore>(() => ({ liked: {} }))

const BATCH_MS = 20

const watched = new Map<string, { ref: LikeRef; count: number }>()
const queued = new Map<string, LikeRef>()
const asked = new Set<string>()
/** Changes on every write, so a slow lookup never overwrites a newer answer. */
const versions = new Map<string, number>()
/** Toggles on their way to the server. `touched`: an event came in meanwhile. */
const ops = new Map<string, { want: boolean; touched: boolean; done: Promise<void> }>()
const listeners = new Set<() => void>()
let timer: ReturnType<typeof setTimeout> | null = null
/** Goes up on reset, so answers for the last user are dropped. */
let session = 0

function write(values: Record<string, string | null>) {
  for (const k of Object.keys(values)) versions.set(k, (versions.get(k) ?? 0) + 1)
  useLikes.setState((s) => ({ liked: { ...s.liked, ...values } }))
}

function changed() {
  for (const fn of listeners) fn()
}

/** Run `fn` whenever the user's likes change. Returns the way to stop. */
export function onLikesChanged(fn: () => void): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

function ask(ref: LikeRef) {
  const k = refKey(ref)
  if (asked.has(k)) return
  asked.add(k)
  queued.set(k, ref)
  timer ??= setTimeout(flush, BATCH_MS)
}

function flush() {
  timer = null
  const all = [...queued]
  queued.clear()
  for (let i = 0; i < all.length; i += MAX_LOOKUP) void lookup(all.slice(i, i + MAX_LOOKUP))
}

async function lookup(batch: [string, LikeRef][]) {
  const mine = session
  const before = batch.map(([k]) => versions.get(k) ?? 0)
  try {
    const liked = await lookupLikes(batch.map(([k, ref]) => ({ ...ref, id: k })))
    if (mine !== session) return
    const values: Record<string, string | null> = {}
    batch.forEach(([k], i) => {
      if (ops.has(k) || (versions.get(k) ?? 0) !== before[i]) return
      values[k] = liked[k] ?? null
    })
    write(values)
  } catch {
    // The heart stays empty. The next one shown for this item asks again.
    if (mine === session) for (const [k] of batch) asked.delete(k)
  }
}

/** Set a like. Shows at once; goes back, with a message, if the server refuses. */
export function setLiked(ref: LikeRef, want: boolean): Promise<void> {
  const k = refKey(ref)
  const known = useLikes.getState().liked[k] ?? null
  write({ [k]: want ? (known ?? '') : null })
  const running = ops.get(k)
  if (running) {
    running.want = want
    return running.done
  }
  const op = { want, touched: false, done: Promise.resolve() }
  ops.set(k, op)
  op.done = send(k, ref, op, known)
  return op.done
}

async function send(k: string, ref: LikeRef, op: { want: boolean; touched: boolean }, server: string | null) {
  const mine = session
  try {
    // The user may change their mind while a request runs. Follow the last wish.
    while (op.want !== (server !== null)) {
      if (op.want) server = (await putLike(ref)).key
      else {
        await deleteLike(ref.kind, server as string, ref.libraryId)
        server = null
      }
      if (mine !== session) return
    }
  } catch {
    if (mine !== session) return
    useToastStore.getState().push(
      op.want ? `Couldn't like "${ref.title}". Try again.` : `Couldn't remove "${ref.title}" from your likes. Try again.`,
      'error',
    )
  }
  ops.delete(k)
  write({ [k]: server })
  // The same item can be on screen under another id, such as a search result
  // and its library copy.
  for (const [other, w] of watched) {
    const same = other !== k && w.ref.kind === ref.kind && w.ref.title.toLowerCase() === ref.title.toLowerCase()
    if (same || (other === k && op.touched)) reask(other, w.ref)
  }
  changed()
}

function reask(k: string, ref: LikeRef) {
  asked.delete(k)
  ask(ref)
}

export function toggleLike(ref: LikeRef): Promise<void> {
  return setLiked(ref, useLikes.getState().liked[refKey(ref)] == null)
}

/** The server dropped this like by itself, as "Not this song" does. */
export function markUnliked(ref: LikeRef) {
  write({ [refKey(ref)]: null })
  changed()
}

/** Learn from a list of likes, so its rows need no lookup. */
export function seedLikes(likes: Like[]) {
  const known = useLikes.getState().liked
  const values: Record<string, string | null> = {}
  for (const l of likes) {
    const k = refKey(l)
    asked.add(k)
    if (known[k] === undefined && !ops.has(k)) values[k] = l.key
  }
  if (Object.keys(values).length) write(values)
}

/** Ask again about everything on screen, and forget the rest. */
export function refreshLikes() {
  asked.clear()
  const kept: Record<string, string | null> = {}
  const { liked } = useLikes.getState()
  for (const k of Object.keys(liked)) if (watched.has(k) || ops.has(k)) kept[k] = liked[k]
  useLikes.setState({ liked: kept })
  for (const { ref } of watched.values()) ask(ref)
  changed()
}

/** Apply a change made in another tab, on another device or by the server. */
export function applyLikesEvent(ev: LikesChangedEvent) {
  if (ev.resync) {
    refreshLikes()
    return
  }
  const values: Record<string, string | null> = {}
  const put = (k: string, v: string | null) => {
    const op = ops.get(k)
    if (op) op.touched = true
    else values[k] = v
  }
  const { liked } = useLikes.getState()
  for (const c of ev.changes ?? []) {
    const v = c.liked ? c.key : null
    if (c.libraryId) put(`${c.kind}:library:${c.libraryId}`, v)
    if (c.source && c.externalId) put(`${c.kind}:${c.source}:${c.externalId}`, v)
    if (!c.liked) {
      for (const [k, key] of Object.entries(liked)) if (key === c.key && k.startsWith(`${c.kind}:`)) put(k, null)
    }
  }
  write(values)
  changed()
}

/** Forget everything: the user signed out. */
export function resetLikes() {
  session++
  if (timer) clearTimeout(timer)
  timer = null
  queued.clear()
  asked.clear()
  versions.clear()
  ops.clear()
  useLikes.setState({ liked: {} })
}

/** Whether the user likes this. False until known. */
export function useLiked(ref: LikeRef | null): boolean {
  const k = ref ? refKey(ref) : ''
  useEffect(() => {
    if (!ref) return
    const w = watched.get(k)
    if (w) w.count++
    else watched.set(k, { ref, count: 1 })
    ask(ref)
    return () => {
      const cur = watched.get(k)
      if (cur && --cur.count === 0) watched.delete(k)
    }
    // The key names the ref; the rest is only a description of it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [k])
  return useLikes((s) => (k ? s.liked[k] != null : false))
}

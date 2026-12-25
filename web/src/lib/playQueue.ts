import type { Track } from './types'

// The play queue as pure data. The array IS the play order: whatever sits after
// `index` plays next, in that order, shuffled or not. That keeps the queue view,
// preloading, a reload and other devices in agreement without any of them
// needing to know how the order came about.
//
// Upcoming songs come in two blocks, the way Spotify shows them:
//   [ ...played, current, ...queued by the listener, ...rest of the context ]
// Songs the listener queued carry `queued` and always play before the rest.
// Each context song remembers its place in the original list (`pos`), so
// turning shuffle off can put the album back in order.

export interface QueueTrack extends Track {
  /** The listener queued this song ("Play next" / "Add to queue"). */
  queued?: boolean
  /** Place in the original list the queue was started from. */
  pos?: number
}

export interface PlayQueue {
  items: QueueTrack[]
  /** The current song, or -1 when the queue is empty. */
  index: number
}

export const EMPTY_QUEUE: PlayQueue = { items: [], index: -1 }

function clean(t: QueueTrack, extra: Partial<QueueTrack>): QueueTrack {
  const copy: QueueTrack = { ...t }
  delete copy.queued
  delete copy.pos
  return Object.assign(copy, extra)
}

function clampIndex(items: QueueTrack[], index: number): number {
  return items.length ? Math.min(Math.max(index, 0), items.length - 1) : -1
}

function nextPos(items: QueueTrack[]): number {
  let max = -1
  for (const t of items) if (t.pos !== undefined && t.pos > max) max = t.pos
  return max + 1
}

/** Fisher-Yates, on a copy. */
function shuffled<T>(list: T[], random: () => number): T[] {
  const out = list.slice()
  for (let i = out.length - 1; i > 0; i--) {
    const j = Math.floor(random() * (i + 1))
    ;[out[i], out[j]] = [out[j], out[i]]
  }
  return out
}

/** Start a new queue from a list of songs. */
export function startQueue(tracks: Track[], index: number): PlayQueue {
  const items = tracks.map((t, i) => clean(t, { pos: i }))
  return { items, index: clampIndex(items, index) }
}

/**
 * Take over a saved queue, or one from another device. Its order is kept as is.
 * Queues saved before songs remembered their place get one now.
 */
export function restoreQueue(items: QueueTrack[], index: number): PlayQueue {
  const known = items.some((t) => t.pos !== undefined)
  return {
    items: known ? items.slice() : items.map((t, i) => (t.queued ? t : { ...t, pos: i })),
    index: clampIndex(items, index),
  }
}

/** How many songs right after the current one were queued by the listener. */
export function queuedCount(q: PlayQueue): number {
  let n = 0
  while (q.items[q.index + 1 + n]?.queued) n++
  return n
}

function insertQueued(q: PlayQueue, tracks: Track[], at: number): PlayQueue {
  if (tracks.length === 0) return q
  if (q.items.length === 0) return startQueue(tracks, 0)
  const add = tracks.map((t) => clean(t, { queued: true }))
  return { items: [...q.items.slice(0, at), ...add, ...q.items.slice(at)], index: q.index }
}

/** "Play next": right after the current song, ahead of anything queued earlier. */
export function playNext(q: PlayQueue, tracks: Track[]): PlayQueue {
  return insertQueued(q, tracks, q.index + 1)
}

/** "Add to queue": after the songs already queued, before the rest of the context. */
export function addToQueue(q: PlayQueue, tracks: Track[]): PlayQueue {
  return insertQueued(q, tracks, q.index + 1 + queuedCount(q))
}

/** Continue the context: radio and the DJ add their next songs at the very end. */
export function appendToContext(q: PlayQueue, tracks: Track[]): PlayQueue {
  if (tracks.length === 0) return q
  const base = nextPos(q.items)
  const items = [...q.items, ...tracks.map((t, i) => clean(t, { pos: base + i }))]
  return { items, index: q.index < 0 ? 0 : q.index }
}

export function removeAt(q: PlayQueue, i: number): PlayQueue {
  if (i < 0 || i >= q.items.length) return q
  const items = q.items.filter((_, idx) => idx !== i)
  return { items, index: clampIndex(items, i < q.index ? q.index - 1 : q.index) }
}

/** Drop the upcoming songs the listener queued. */
export function clearQueued(q: PlayQueue): PlayQueue {
  const n = queuedCount(q)
  if (n === 0) return q
  return { items: [...q.items.slice(0, q.index + 1), ...q.items.slice(q.index + 1 + n)], index: q.index }
}

/** Move one entry; the current song stays current. */
export function moveItem(q: PlayQueue, from: number, to: number): PlayQueue {
  const n = q.items.length
  if (from < 0 || from >= n || to < 0 || to >= n || from === to) return q
  const items = q.items.slice()
  const [item] = items.splice(from, 1)
  items.splice(to, 0, item)
  // Follow the current entry by position: the same song can be queued twice.
  let index = q.index
  if (from === q.index) index = to
  else if (from < q.index && to >= q.index) index = q.index - 1
  else if (from > q.index && to <= q.index) index = q.index + 1
  // Dropped in front of a queued song, an entry joins that block; dragged out
  // of it into the context, it leaves. Otherwise "add to queue" would land in
  // the wrong place afterwards.
  if (to > index) {
    const after = items[to + 1]?.queued === true
    const before = to - 1 > index && items[to - 1].queued === true
    const joins = after || (item.queued === true && (before || to === index + 1))
    if (joins !== (item.queued === true)) {
      items[to] = joins ? { ...item, queued: true } : clean(item, { pos: item.pos ?? nextPos(items) })
    }
  }
  return { items, index }
}

/** Shuffle everything the context still has to offer; queued songs stay next. */
export function shuffleQueue(q: PlayQueue, random: () => number = Math.random): PlayQueue {
  if (q.index < 0) return q
  const queued = q.items.slice(q.index + 1, q.index + 1 + queuedCount(q))
  const rest = q.items.filter((t, i) => i !== q.index && !t.queued)
  return { items: [q.items[q.index], ...queued, ...shuffled(rest, random)], index: 0 }
}

/** Put the context back in its original order, continuing from the current song. */
export function unshuffleQueue(q: PlayQueue): PlayQueue {
  if (q.index < 0) return q
  const current = q.items[q.index]
  const queued = q.items.slice(q.index + 1, q.index + 1 + queuedCount(q))
  const context = q.items
    .filter((t) => t !== current && !t.queued)
    .sort((a, b) => (a.pos ?? Infinity) - (b.pos ?? Infinity))
  // A queued song has no place of its own: carry on after the last context
  // song that played before it.
  let place = current.queued ? undefined : current.pos
  for (let i = q.index - 1; place === undefined && i >= 0; i--) if (!q.items[i].queued) place = q.items[i].pos
  const at = place === undefined ? -1 : place
  const before = context.filter((t) => (t.pos ?? Infinity) <= at)
  const after = context.filter((t) => (t.pos ?? Infinity) > at)
  return { items: [...before, current, ...queued, ...after], index: before.length }
}

/**
 * Where the queue starts over on repeat: the listener's queued songs were for
 * one play only, so they do not come around again (unless nothing else is left).
 */
export function wrapQueue(q: PlayQueue): PlayQueue {
  const context = q.items.filter((t) => !t.queued)
  return { items: context.length ? context : q.items, index: q.items.length ? 0 : -1 }
}

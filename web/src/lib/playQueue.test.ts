import { describe, expect, it } from 'vitest'
import {
  addToQueue, appendToContext, clearQueued, moveItem, playNext, queuedCount, removeAt, restoreQueue,
  shuffleQueue, startQueue, unshuffleQueue, wrapQueue, type PlayQueue,
} from './playQueue'
import type { Track } from './types'

const track = (id: string) => ({ id, title: id }) as Track
const list = (ids: string) => ids.split('').map(track)
const ids = (q: PlayQueue) => q.items.map((t) => t.id).join('')
const current = (q: PlayQueue) => q.items[q.index]?.id
// A small fixed-seed generator, so shuffles are repeatable.
const seeded = () => {
  let x = 7
  return () => ((x = (x * 16807) % 2147483647) - 1) / 2147483646
}

describe('playQueue', () => {
  it('plays queued songs in the order they were added, before the rest', () => {
    let q = startQueue(list('abcd'), 1)
    q = addToQueue(q, list('x'))
    q = addToQueue(q, list('yz'))
    expect(ids(q)).toBe('abxyzcd')
    expect(current(q)).toBe('b')
    expect(queuedCount(q)).toBe(3)
  })

  it('play next jumps ahead of songs already queued', () => {
    let q = addToQueue(startQueue(list('abc'), 0), list('x'))
    q = playNext(q, list('yz'))
    expect(ids(q)).toBe('ayzxbc')
  })

  it('queueing into an empty player starts a queue', () => {
    const q = addToQueue({ items: [], index: -1 }, list('xy'))
    expect(ids(q)).toBe('xy')
    expect(current(q)).toBe('x')
  })

  it('radio songs go to the end, after queued songs', () => {
    const q = appendToContext(addToQueue(startQueue(list('ab'), 0), list('x')), list('cd'))
    expect(ids(q)).toBe('axbcd')
  })

  it('shuffle keeps the current song and queued songs, and covers every other song once', () => {
    const q = shuffleQueue(addToQueue(startQueue(list('abcdefgh'), 3), list('xy')), seeded())
    expect(current(q)).toBe('d')
    expect(ids(q).slice(0, 3)).toBe('dxy')
    expect(ids(q).slice(3).split('').sort().join('')).toBe('abcefgh')
    expect(ids(q).slice(3)).not.toBe('abcefgh')
  })

  it('turning shuffle off restores the original order around the current song', () => {
    let q = shuffleQueue(startQueue(list('abcdef'), 2), seeded())
    q = { ...q, index: 3 }
    const playing = current(q)
    q = unshuffleQueue(q)
    expect(ids(q)).toBe('abcdef')
    expect(current(q)).toBe(playing)
  })

  it('turning shuffle off while a queued song plays continues the context after it', () => {
    let q = shuffleQueue(startQueue(list('abcd'), 1), seeded())
    q = addToQueue(q, list('xy'))
    q = { ...q, index: 1 } // x is playing; b played before it
    q = unshuffleQueue(q)
    expect(ids(q)).toBe('abxycd')
    expect(current(q)).toBe('x')
  })

  it('queueing a song leaves the shuffled order alone', () => {
    const q = shuffleQueue(startQueue(list('abcdef'), 0), seeded())
    const after = addToQueue(q, list('x'))
    expect(ids(after).replace('x', '')).toBe(ids(q))
  })

  it('moves entries and follows the current one even when a song is in the queue twice', () => {
    const q = startQueue(list('abab'), 2)
    expect(moveItem(q, 0, 3)).toMatchObject({ index: 1 })
    expect(ids(moveItem(q, 0, 3))).toBe('baba')
    expect(moveItem(q, 2, 0).index).toBe(0)
    expect(moveItem(q, 3, 0).index).toBe(3)
  })

  it('a song dragged into the queued block joins it, and one dragged out leaves it', () => {
    const q = addToQueue(startQueue(list('abcd'), 0), list('xy')) // a [x y] b c d
    const joined = moveItem(q, 5, 1)
    expect(ids(joined)).toBe('adxybc')
    expect(queuedCount(joined)).toBe(3)
    const left = moveItem(q, 1, 4)
    expect(ids(left)).toBe('aybcxd')
    expect(queuedCount(left)).toBe(1)
  })

  it('reordering two queued songs keeps both queued', () => {
    const q = addToQueue(startQueue(list('ab'), 0), list('xy'))
    expect(queuedCount(moveItem(q, 1, 2))).toBe(2)
    expect(queuedCount(moveItem(q, 2, 1))).toBe(2)
  })

  it('removes entries and keeps the current song', () => {
    const q = startQueue(list('abc'), 1)
    expect(removeAt(q, 0)).toMatchObject({ index: 0 })
    expect(current(removeAt(q, 0))).toBe('b')
    expect(current(removeAt(q, 2))).toBe('b')
    expect(current(removeAt(startQueue(list('abc'), 2), 2))).toBe('b')
    expect(removeAt(startQueue(list('a'), 0), 0)).toEqual({ items: [], index: -1 })
  })

  it('clears only the upcoming queued songs', () => {
    const q = clearQueued(addToQueue(startQueue(list('abc'), 0), list('xy')))
    expect(ids(q)).toBe('abc')
  })

  it('queued songs do not come around again on repeat', () => {
    const q = wrapQueue({ ...addToQueue(startQueue(list('ab'), 0), list('x')), index: 2 })
    expect(ids(q)).toBe('ab')
    expect(q.index).toBe(0)
  })

  it('restores a queue saved before songs remembered their place', () => {
    const q = restoreQueue(list('abc'), 9)
    expect(q.index).toBe(2)
    expect(q.items.map((t) => t.pos)).toEqual([0, 1, 2])
  })

  it('starting from a queue view does not carry the old flags over', () => {
    const old = addToQueue(startQueue(list('ab'), 0), list('x'))
    expect(queuedCount(startQueue(old.items, 0))).toBe(0)
  })
})

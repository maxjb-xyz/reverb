// Autoplay: when an album, playlist or single song is about to run out, line up
// similar songs. Once the first of them plays, the queue simply is a radio
// station and lib/radio keeps it going.

import type { AudioEngine, PlayerState } from './audioEngine'
import { getNext, type EngineNextRequest, type EngineStation } from './engineApi'
import { getPlayContext, type PlayContext } from './playContext'
import { continueAsRadio, rememberPicks } from './radio'

/** Look for more once this many songs (or fewer) are left after the current one. */
const FILL_AT = 1
const BATCH = 15
const RETRY_MS = 15_000
/** Queues that already refill themselves. */
const SELF_FILLING = new Set(['radio', 'dj'])

interface Lined {
  ids: Set<string>
  /** Where the added songs start: the same song may also sit earlier. */
  from: number
  station: EngineStation
  req: EngineNextRequest
}

export function startAutoplay(
  engine: Pick<AudioEngine, 'subscribe' | 'getState' | 'enqueue'>,
  enabled: () => boolean,
  fetchFn: typeof getNext = getNext,
  getContext: () => PlayContext = getPlayContext,
): () => void {
  let lined: Lined | null = null
  let fetching = false
  let waitUntil = 0
  let dryFor = '' // the song nothing similar was found for

  const check = (s: PlayerState) => {
    const cur = s.queue[s.index]
    if (lined) {
      const l = lined
      if (cur && s.index >= l.from && l.ids.has(cur.id)) {
        lined = null
        continueAsRadio(l.station, l.req)
        return
      }
      if (s.queue.some((t, i) => i > s.index && l.ids.has(t.id))) return
      lined = null // the listener played something else or cleared them
    }
    if (!s.playing || !cur || fetching || !enabled() || s.repeat !== 'off') return
    if (SELF_FILLING.has(getContext().kind)) return
    if (s.queue.length - 1 - s.index > FILL_AT) return
    const seed = s.queue[s.queue.length - 1]
    if (dryFor === seed.id || Date.now() < waitUntil) return
    fetching = true
    const req: EngineNextRequest = { seed: { kind: 'track', id: seed.id, title: seed.title, artist: seed.artist } }
    fetchFn({ ...req, n: BATCH, exclude: s.queue.slice(-500).map((t) => t.id) })
      .then((res) => {
        const now = engine.getState()
        // Only if that is still the queue we were asked to continue.
        if (now.queue[now.queue.length - 1]?.id !== seed.id || now.repeat !== 'off' || !enabled()) return
        const have = new Set(now.queue.map((t) => t.id))
        const fresh = rememberPicks(res.items).filter((t) => !have.has(t.id))
        if (fresh.length === 0) {
          dryFor = seed.id
          return
        }
        lined = { ids: new Set(fresh.map((t) => t.id)), from: now.queue.length, station: res.station, req }
        for (const t of fresh) engine.enqueue(t)
      })
      .catch(() => {
        waitUntil = Date.now() + RETRY_MS
      })
      .then(() => {
        fetching = false
      })
  }
  return engine.subscribe(check)
}

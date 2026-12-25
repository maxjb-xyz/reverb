// Volume levelling: looks up how loud the current and upcoming songs are and
// hands the engine the gain for each. Songs the server hasn't measured yet are
// asked for again a few times while they are still relevant.

import { api } from './api'
import type { AudioEngine, PlayerState } from './audioEngine'

interface LoudnessResponse {
  gains: Record<string, number>
  pending: string[]
}

/** The current song and this many after it. */
const AHEAD = 3
const ASK_AGAIN_MS = 4000
const MAX_ASKS = 10

export function fetchLoudness(ids: string[]): Promise<LoudnessResponse> {
  return api.get<LoudnessResponse>(`/library/loudness?ids=${ids.map(encodeURIComponent).join(',')}`)
}

export function startLoudness(
  engine: Pick<AudioEngine, 'subscribe' | 'getState' | 'setTrackGain'>,
  enabled: () => boolean,
  fetchFn: typeof fetchLoudness = fetchLoudness,
): () => void {
  const asks = new Map<string, number>() // Infinity: settled
  let timer: ReturnType<typeof setTimeout> | null = null
  let busy = false
  let stopped = false
  let lastKey = ''

  const wanted = (s: PlayerState): string[] => {
    const ids = s.queue.slice(Math.max(0, s.index), s.index + 1 + AHEAD).map((t) => t.id)
    return [...new Set(ids)].filter((id) => id && (asks.get(id) ?? 0) < MAX_ASKS)
  }

  const ask = async () => {
    if (busy || stopped || !enabled()) return
    const ids = wanted(engine.getState())
    if (ids.length === 0) return
    busy = true
    for (const id of ids) asks.set(id, (asks.get(id) ?? 0) + 1)
    let again: boolean
    try {
      const res = await fetchFn(ids)
      const pending = new Set(res.pending)
      for (const id of ids) {
        if (res.gains[id] !== undefined) engine.setTrackGain(id, res.gains[id])
        if (!pending.has(id)) asks.set(id, Infinity)
      }
      again = pending.size > 0
    } catch {
      again = true
    }
    busy = false
    if (stopped) return
    if (again) {
      if (timer) clearTimeout(timer)
      timer = setTimeout(() => void ask(), ASK_AGAIN_MS)
    } else if (wanted(engine.getState()).some((id) => !asks.has(id))) {
      void ask() // the queue moved on while we were asking
    }
  }

  const unsubscribe = engine.subscribe((s) => {
    const key = s.queue.slice(Math.max(0, s.index), s.index + 1 + AHEAD).map((t) => t.id).join(' ')
    if (key === lastKey) return
    lastKey = key
    void ask()
  })
  return () => {
    stopped = true
    if (timer) clearTimeout(timer)
    unsubscribe()
  }
}

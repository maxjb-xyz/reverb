import type { Track } from './types'

// Volume normalization from the ReplayGain values in the files' tags. The gain
// is applied through the audio element's own volume, never through Web Audio:
// routed playback can stop when an iPhone locks. An element cannot play louder
// than its file, so quiet songs are only raised as far as the volume slider
// leaves room.

export type NormalizationMode = 'off' | 'track' | 'album'

export const NORMALIZATION_MODES: NormalizationMode[] = ['off', 'track', 'album']

const num = (v: unknown): number | undefined => (typeof v === 'number' && Number.isFinite(v) ? v : undefined)

/**
 * The linear gain for a track: 1 when normalization is off or the track has no
 * values. Never lifts the track's peak above full scale; without a known peak
 * it only turns down.
 */
export function normalizationGain(track: Track | null | undefined, mode: NormalizationMode): number {
  const rg = track?.replayGain
  if (!rg || mode === 'off') return 1
  const own = { gain: num(rg.trackGain), peak: num(rg.trackPeak) }
  const album = { gain: num(rg.albumGain), peak: num(rg.albumPeak) }
  // Use the other kind when the preferred one is missing.
  const order = mode === 'album' ? [album, own] : [own, album]
  const pick = order.find((v) => v.gain !== undefined)
  if (!pick) return 1
  const peak = pick.peak !== undefined && pick.peak > 0 ? pick.peak : 1
  return Math.min(10 ** (pick.gain! / 20), 1 / peak)
}

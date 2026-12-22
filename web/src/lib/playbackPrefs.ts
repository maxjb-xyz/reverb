import { MAX_CROSSFADE_MS } from './audioEngine'
import type { StreamQuality } from './libraryApi'
import { cleanGains, type EqualizerPrefs } from './equalizer'
import { NORMALIZATION_MODES, type NormalizationMode } from './normalization'

// Playback preferences that belong to this device rather than the account,
// the way crossfade does on most players: a laptop and a phone can differ.

const KEY = 'reverb.playback.v1'

export interface PlaybackPrefs {
  /** Crossfade length in ms; 0 = off. */
  crossfadeMs: number
  /** Which quality to ask the server for. */
  streamQuality: StreamQuality
  /** Which ReplayGain values even out loudness. */
  normalization: NormalizationMode
  equalizer: EqualizerPrefs
}

const QUALITIES: StreamQuality[] = ['original', 'high', 'normal', 'low']

function defaults(): PlaybackPrefs {
  return { crossfadeMs: 0, streamQuality: 'original', normalization: 'track', equalizer: { enabled: false, gains: cleanGains([]) } }
}

function storage(): Storage | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage
  } catch {
    return null // storage blocked (private mode, embedded contexts)
  }
}

/** Everything stored, including keys this build does not know. */
function readRaw(): Record<string, unknown> {
  try {
    const v: unknown = JSON.parse(storage()?.getItem(KEY) ?? '{}')
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {}
  } catch {
    return {}
  }
}

export function loadPlaybackPrefs(): PlaybackPrefs {
  const v = readRaw() as Partial<PlaybackPrefs>
  const d = defaults()
  const ms = typeof v.crossfadeMs === 'number' && Number.isFinite(v.crossfadeMs) ? v.crossfadeMs : 0
  return {
    crossfadeMs: Math.min(MAX_CROSSFADE_MS, Math.max(0, ms)),
    streamQuality: QUALITIES.find((q) => q === v.streamQuality) ?? d.streamQuality,
    normalization: NORMALIZATION_MODES.find((m) => m === v.normalization) ?? d.normalization,
    equalizer: { enabled: v.equalizer?.enabled === true, gains: cleanGains(v.equalizer?.gains) },
  }
}

/** Save the given settings; the others keep their stored values. */
export function savePlaybackPrefs(p: Partial<PlaybackPrefs>): void {
  try {
    storage()?.setItem(KEY, JSON.stringify({ ...readRaw(), ...p }))
  } catch {
    // quota or blocked storage: the setting still applies for this session
  }
}

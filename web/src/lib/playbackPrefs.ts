import { create } from 'zustand'
import { MAX_CROSSFADE_MS } from './audioEngine'

// Playback preferences that belong to this device rather than the account,
// the way crossfade does on most players: a laptop and a phone can differ.

const KEY = 'reverb.playback.v1'

/**
 * How much data streaming may use. `original` plays the file as it is; the
 * others ask the server for an MP3 of at most that many kbps.
 */
export type StreamQuality = 'original' | 'high' | 'normal' | 'low'

export const QUALITY_KBPS: Record<StreamQuality, number> = { original: 0, high: 256, normal: 160, low: 96 }

export interface PlaybackPrefs {
  /** Crossfade length in ms; 0 = off. */
  crossfadeMs: number
  /** Even out loudness between songs. */
  normalize: boolean
  /** Keep playing similar songs when the queue runs out. */
  autoplay: boolean
  /** Streaming quality. */
  quality: StreamQuality
  /** Quality of songs saved for offline listening. */
  offlineQuality: StreamQuality
}

const DEFAULTS: PlaybackPrefs = {
  crossfadeMs: 0,
  normalize: true,
  autoplay: true,
  quality: 'original',
  offlineQuality: 'original',
}

function storage(): Storage | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage
  } catch {
    return null // storage blocked (private mode, embedded contexts)
  }
}

const isQuality = (v: unknown): v is StreamQuality => typeof v === 'string' && Object.hasOwn(QUALITY_KBPS, v)

function parse(raw: string | null | undefined): PlaybackPrefs {
  if (!raw) return { ...DEFAULTS }
  try {
    const v = JSON.parse(raw) as Partial<PlaybackPrefs>
    const ms = typeof v.crossfadeMs === 'number' && Number.isFinite(v.crossfadeMs) ? v.crossfadeMs : 0
    return {
      crossfadeMs: Math.min(MAX_CROSSFADE_MS, Math.max(0, ms)),
      normalize: typeof v.normalize === 'boolean' ? v.normalize : DEFAULTS.normalize,
      autoplay: typeof v.autoplay === 'boolean' ? v.autoplay : DEFAULTS.autoplay,
      quality: isQuality(v.quality) ? v.quality : DEFAULTS.quality,
      offlineQuality: isQuality(v.offlineQuality) ? v.offlineQuality : DEFAULTS.offlineQuality,
    }
  } catch {
    return { ...DEFAULTS }
  }
}

export function loadPlaybackPrefs(): PlaybackPrefs {
  return parse(storage()?.getItem(KEY))
}

/** The preferences as a store, for settings screens. */
export const usePlaybackPrefs = create<PlaybackPrefs>(() => loadPlaybackPrefs())

export function savePlaybackPrefs(p: PlaybackPrefs): void {
  usePlaybackPrefs.setState(p)
  try {
    storage()?.setItem(KEY, JSON.stringify(p))
  } catch {
    // quota or blocked storage: the setting still applies for this session
  }
}

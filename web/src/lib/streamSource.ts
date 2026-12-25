import { offlineUrl } from './offlineStore'
import { usePlaybackPrefs } from './playbackPrefs'
import { qualityUrl } from './streamQuality'
import type { Track } from './types'

/** What the player loads for a song: the copy on this device, or the stream. */
export function streamSrc(track: Track): string {
  return offlineUrl(track.id) ?? qualityUrl(track, usePlaybackPrefs.getState().quality)
}

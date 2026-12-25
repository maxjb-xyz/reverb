import { streamUrl } from './libraryApi'
import { QUALITY_KBPS, type StreamQuality } from './playbackPrefs'
import type { Track } from './types'

/**
 * Where a song streams from at a quality. A file already at or under the
 * chosen bitrate is played as it is: converting it would only cost quality.
 */
export function qualityUrl(track: Pick<Track, 'id' | 'bitRate'>, quality: StreamQuality): string {
  const kbps = QUALITY_KBPS[quality]
  const url = streamUrl(track.id)
  if (kbps === 0 || (track.bitRate > 0 && track.bitRate <= kbps)) return url
  return `${url}?maxBitRate=${kbps}&format=mp3`
}

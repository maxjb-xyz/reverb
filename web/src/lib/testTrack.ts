import type { Track } from './types'

/** A library song for tests. */
export function testTrack(id: string, over: Partial<Track> = {}): Track {
  return {
    id, title: `Song ${id}`, albumId: 'al', album: 'Album', artistId: 'ar', artist: 'Artist', coverArtId: '',
    trackNumber: 1, discNumber: 1, durationMs: 200_000, bitRate: 320, suffix: 'mp3', contentType: 'audio/mpeg', ...over,
  }
}

import { beforeEach, describe, expect, it } from 'vitest'
import { loadPlaybackPrefs, savePlaybackPrefs } from './playbackPrefs'

beforeEach(() => localStorage.clear())

describe('playbackPrefs', () => {
  it('defaults to no crossfade', () => {
    expect(loadPlaybackPrefs()).toEqual({ crossfadeMs: 0, streamQuality: 'original' })
  })

  it('round-trips through localStorage', () => {
    savePlaybackPrefs({ crossfadeMs: 6000, streamQuality: 'low' })
    expect(loadPlaybackPrefs()).toEqual({ crossfadeMs: 6000, streamQuality: 'low' })
  })

  it('ignores garbage and out-of-range values', () => {
    localStorage.setItem('reverb.playback.v1', '{not json')
    expect(loadPlaybackPrefs()).toEqual({ crossfadeMs: 0, streamQuality: 'original' })
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ crossfadeMs: 99_000 }))
    expect(loadPlaybackPrefs()).toEqual({ crossfadeMs: 12_000, streamQuality: 'original' })
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ crossfadeMs: 'x' }))
    expect(loadPlaybackPrefs()).toEqual({ crossfadeMs: 0, streamQuality: 'original' })
  })

  it('falls back to the original for an unknown quality', () => {
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ streamQuality: 'best' }))
    expect(loadPlaybackPrefs().streamQuality).toBe('original')
  })
})

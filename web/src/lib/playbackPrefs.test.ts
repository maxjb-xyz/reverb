import { beforeEach, describe, expect, it } from 'vitest'
import { loadPlaybackPrefs, savePlaybackPrefs } from './playbackPrefs'

beforeEach(() => localStorage.clear())

const defaults = { crossfadeMs: 0, normalize: true, autoplay: true, quality: 'original', offlineQuality: 'original' }

describe('playbackPrefs', () => {
  it('defaults to full quality, even loudness and no crossfade', () => {
    expect(loadPlaybackPrefs()).toEqual(defaults)
  })

  it('round-trips through localStorage', () => {
    const prefs = { crossfadeMs: 6000, normalize: false, autoplay: false, quality: 'low', offlineQuality: 'normal' } as const
    savePlaybackPrefs(prefs)
    expect(loadPlaybackPrefs()).toEqual(prefs)
  })

  it('ignores garbage and out-of-range values', () => {
    localStorage.setItem('reverb.playback.v1', '{not json')
    expect(loadPlaybackPrefs()).toEqual(defaults)
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ crossfadeMs: 99_000 }))
    expect(loadPlaybackPrefs()).toEqual({ ...defaults, crossfadeMs: 12_000 })
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ crossfadeMs: 'x', quality: 'toString', normalize: 1 }))
    expect(loadPlaybackPrefs()).toEqual(defaults)
  })
})

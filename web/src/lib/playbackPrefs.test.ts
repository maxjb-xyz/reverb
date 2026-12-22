import { beforeEach, describe, expect, it } from 'vitest'
import { loadPlaybackPrefs, savePlaybackPrefs } from './playbackPrefs'

beforeEach(() => localStorage.clear())

describe('playbackPrefs', () => {
  it('defaults to no crossfade', () => {
    expect(loadPlaybackPrefs()).toMatchObject({ crossfadeMs: 0 })
  })

  it('defaults to track normalization and no equalizer', () => {
    const p = loadPlaybackPrefs()
    expect(p.normalization).toBe('track')
    expect(p.equalizer).toEqual({ enabled: false, gains: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0] })
  })

  it('saves some settings without losing the others, known or not', () => {
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ crossfadeMs: 3000, fromAnotherBuild: 'high' }))
    savePlaybackPrefs({ normalization: 'album' })
    savePlaybackPrefs({ equalizer: { enabled: true, gains: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10] } })
    expect(loadPlaybackPrefs()).toMatchObject({
      crossfadeMs: 3000, normalization: 'album', equalizer: { enabled: true, gains: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10] },
    })
    expect(JSON.parse(localStorage.getItem('reverb.playback.v1')!).fromAnotherBuild).toBe('high')
  })

  it('falls back on broken normalization and equalizer values', () => {
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ normalization: 'loud', equalizer: 'on' }))
    expect(loadPlaybackPrefs()).toMatchObject({ normalization: 'track', equalizer: { enabled: false } })
    localStorage.setItem('reverb.playback.v1', 'null')
    expect(loadPlaybackPrefs().crossfadeMs).toBe(0)
  })

  it('round-trips through localStorage', () => {
    savePlaybackPrefs({ crossfadeMs: 6000 })
    expect(loadPlaybackPrefs()).toMatchObject({ crossfadeMs: 6000 })
  })

  it('ignores garbage and out-of-range values', () => {
    localStorage.setItem('reverb.playback.v1', '{not json')
    expect(loadPlaybackPrefs()).toMatchObject({ crossfadeMs: 0 })
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ crossfadeMs: 99_000 }))
    expect(loadPlaybackPrefs()).toMatchObject({ crossfadeMs: 12_000 })
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ crossfadeMs: 'x' }))
    expect(loadPlaybackPrefs()).toMatchObject({ crossfadeMs: 0 })
  })

  it('keeps the streaming quality, and falls back to the original for an unknown one', () => {
    expect(loadPlaybackPrefs().streamQuality).toBe('original')
    savePlaybackPrefs({ streamQuality: 'low' })
    expect(loadPlaybackPrefs().streamQuality).toBe('low')
    localStorage.setItem('reverb.playback.v1', JSON.stringify({ streamQuality: 'best' }))
    expect(loadPlaybackPrefs().streamQuality).toBe('original')
  })
})

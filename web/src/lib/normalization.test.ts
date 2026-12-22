import { describe, expect, it } from 'vitest'
import { makeTrack } from '../test/factories'
import { normalizationGain } from './normalization'
import type { ReplayGain } from './types'

const t = (replayGain?: ReplayGain) => ({ ...makeTrack(), replayGain })

describe('normalizationGain', () => {
  it('leaves a track alone when off, untagged or unknown', () => {
    expect(normalizationGain(t({ trackGain: -6 }), 'off')).toBe(1)
    expect(normalizationGain(t(), 'track')).toBe(1)
    expect(normalizationGain(t({}), 'track')).toBe(1)
    expect(normalizationGain(null, 'track')).toBe(1)
  })

  it('uses the values of the mode, or the other kind when missing', () => {
    const both = t({ trackGain: -6, albumGain: -12, trackPeak: 1, albumPeak: 1 })
    expect(normalizationGain(both, 'track')).toBeCloseTo(0.501, 3)
    expect(normalizationGain(both, 'album')).toBeCloseTo(0.251, 3)
    expect(normalizationGain(t({ albumGain: -6 }), 'track')).toBeCloseTo(0.501, 3)
    expect(normalizationGain(t({ trackGain: -6 }), 'album')).toBeCloseTo(0.501, 3)
  })

  it('never lifts the peak past full scale', () => {
    expect(normalizationGain(t({ trackGain: 6, trackPeak: 0.8 }), 'track')).toBeCloseTo(1.25)
    expect(normalizationGain(t({ trackGain: 6, trackPeak: 0.1 }), 'track')).toBeCloseTo(1.995, 3)
    // A lossy file can peak above full scale: turn it down even at 0 dB.
    expect(normalizationGain(t({ trackGain: 0, trackPeak: 1.25 }), 'track')).toBeCloseTo(0.8)
  })

  it('does not boost without a usable peak, and ignores broken values', () => {
    expect(normalizationGain(t({ trackGain: 6 }), 'track')).toBe(1)
    expect(normalizationGain(t({ trackGain: 6, trackPeak: 0 }), 'track')).toBe(1)
    expect(normalizationGain(t({ trackGain: NaN, albumGain: -6 }), 'track')).toBeCloseTo(0.501, 3)
  })
})

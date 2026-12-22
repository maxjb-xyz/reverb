import { describe, expect, it } from 'vitest'
import { EQ_BANDS, EQ_PRESETS, cleanGains, curvePeakDb, preGain, presetOf } from './equalizer'

const flat = EQ_BANDS.map(() => 0)

describe('equalizer', () => {
  it('has a gain for every band in every preset', () => {
    for (const p of EQ_PRESETS) expect(p.gains).toHaveLength(EQ_BANDS.length)
  })

  it('cleans stored gains', () => {
    expect(cleanGains(undefined)).toEqual(flat)
    expect(cleanGains([99, -99, 'x', NaN, 3])).toEqual([12, -12, 0, 0, 3, 0, 0, 0, 0, 0])
  })

  it('recognises presets', () => {
    expect(presetOf(flat)).toBe('flat')
    expect(presetOf([...EQ_PRESETS[1].gains])).toBe('bass')
    expect(presetOf([1, ...flat.slice(1)])).toBe('custom')
  })

  it('leaves headroom for the highest point of the curve', () => {
    expect(preGain(flat)).toBeCloseTo(1)
    expect(preGain(flat.map(() => -6))).toBe(1) // a cut needs none
    const one = flat.map((_, i) => (i === 5 ? 6 : 0))
    expect(curvePeakDb(one)).toBeCloseTo(6, 1)
    // Neighbouring boosts add up to more than either.
    const wide = flat.map((_, i) => (i === 5 || i === 6 ? 6 : 0))
    expect(curvePeakDb(wide)).toBeGreaterThan(6.5)
    expect(20 * Math.log10(preGain(wide))).toBeCloseTo(-curvePeakDb(wide))
  })
})

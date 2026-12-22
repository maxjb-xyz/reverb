// The equalizer's bands, presets and headroom. The filters themselves live in
// audioMixer.ts; this file is plain numbers.

/** Band centres in Hz. */
export const EQ_BANDS = [31, 62, 125, 250, 500, 1000, 2000, 4000, 8000, 16000] as const
/** The most a band can be raised or lowered, in dB. */
export const EQ_MAX_DB = 12
/** Filter width: about one octave, the distance between bands. */
export const EQ_Q = 1.41

export interface EqualizerPrefs {
  enabled: boolean
  /** One gain in dB per band. */
  gains: number[]
}

export const EQ_PRESETS: { id: string; label: string; gains: number[] }[] = [
  { id: 'flat', label: 'Flat', gains: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0] },
  { id: 'bass', label: 'More bass', gains: [6, 5, 4, 2, 0, 0, 0, 0, 0, 0] },
  { id: 'less-bass', label: 'Less bass', gains: [-6, -5, -4, -2, 0, 0, 0, 0, 0, 0] },
  { id: 'treble', label: 'More treble', gains: [0, 0, 0, 0, 0, 0, 2, 4, 5, 6] },
  { id: 'vocal', label: 'Vocals', gains: [-3, -2, -1, 1, 3, 4, 3, 2, 0, -1] },
  { id: 'loudness', label: 'Low volume', gains: [5, 4, 2, 0, -1, -1, 0, 2, 4, 5] },
]

/** Ten gains within range, whatever was stored. */
export function cleanGains(v: unknown): number[] {
  const list = Array.isArray(v) ? v : []
  return EQ_BANDS.map((_, i) => {
    const g: unknown = list[i]
    return typeof g === 'number' && Number.isFinite(g) ? Math.min(EQ_MAX_DB, Math.max(-EQ_MAX_DB, g)) : 0
  })
}

/** The preset these gains match, or 'custom'. */
export function presetOf(gains: number[]): string {
  return EQ_PRESETS.find((p) => p.gains.every((g, i) => g === gains[i]))?.id ?? 'custom'
}

const RATE = 48_000

/** One peaking filter's effect at frequency `f`, in dB (the Web Audio formula). */
function bandDb(center: number, gain: number, f: number): number {
  if (gain === 0) return 0
  const a = 10 ** (gain / 40)
  const w0 = (2 * Math.PI * center) / RATE
  const alpha = Math.sin(w0) / (2 * EQ_Q)
  const w = (2 * Math.PI * f) / RATE
  // |b0 + b1 z^-1 + b2 z^-2| for z on the unit circle.
  const mag = (b0: number, b1: number, b2: number) =>
    Math.hypot(b0 + b1 * Math.cos(w) + b2 * Math.cos(2 * w), b1 * Math.sin(w) + b2 * Math.sin(2 * w))
  const mid = -2 * Math.cos(w0)
  return 20 * Math.log10(mag(1 + alpha * a, mid, 1 - alpha * a) / mag(1 + alpha / a, mid, 1 - alpha / a))
}

const POINTS = Array.from({ length: 121 }, (_, i) => 20 * 1000 ** (i / 120)) // 20 Hz to 20 kHz

/** The highest point of the whole curve in dB. Neighbouring boosts add up. */
export function curvePeakDb(gains: number[]): number {
  return Math.max(...POINTS.map((f) => EQ_BANDS.reduce((sum, c, i) => sum + bandDb(c, gains[i] ?? 0, f), 0)))
}

/** Linear gain to put before the filters so that boosts do not clip. */
export function preGain(gains: number[]): number {
  return 10 ** (-Math.max(0, curvePeakDb(gains)) / 20)
}

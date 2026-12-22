import { Segmented, Select } from '../ui'
import { EqualizerSettings } from './EqualizerSettings'
import type { NormalizationMode } from '../../lib/normalization'
import type { StreamQuality } from '../../lib/libraryApi'
import { usePlayer } from '../../lib/playerStore'

const CROSSFADE_OPTIONS = [
  { value: 0, label: 'Off' },
  { value: 3000, label: '3 s' },
  { value: 6000, label: '6 s' },
  { value: 9000, label: '9 s' },
  { value: 12000, label: '12 s' },
]

const QUALITY_OPTIONS: { value: StreamQuality; label: string }[] = [
  { value: 'original', label: 'Original' },
  { value: 'high', label: 'High' },
  { value: 'normal', label: 'Normal' },
  { value: 'low', label: 'Low' },
]

const NORMALIZATION_OPTIONS = [
  { value: 'off', label: 'Off' },
  { value: 'track', label: 'Track' },
  { value: 'album', label: 'Album' },
]

/** Playback tab panel: settings for how this device plays music. */
export function PlaybackSection() {
  const crossfadeMs = usePlayer((s) => s.crossfadeMs)
  const setCrossfade = usePlayer((s) => s.setCrossfade)
  const streamQuality = usePlayer((s) => s.streamQuality)
  const setStreamQuality = usePlayer((s) => s.setStreamQuality)
  const normalization = usePlayer((s) => s.normalization)
  const setNormalization = usePlayer((s) => s.setNormalization)
  // A value saved by an older build may not be one of the steps; show the nearest.
  const selected = CROSSFADE_OPTIONS.reduce((best, o) =>
    Math.abs(o.value - crossfadeMs) < Math.abs(best.value - crossfadeMs) ? o : best,
  ).value

  return (
    <div className="space-y-0 divide-y divide-border-subtle">
      <div className="flex flex-col gap-3 py-5 sm:flex-row sm:items-center sm:gap-5">
        <div className="flex-1 min-w-0">
          <div className="text-sm font-bold text-text-primary">Crossfade</div>
          <div className="text-xs text-text-secondary mt-0.5">
            Fade each song into the next instead of stopping between them. Saved on this device.
          </div>
        </div>
        <div className="flex-none">
          <Segmented options={CROSSFADE_OPTIONS} value={selected} onChange={setCrossfade} />
        </div>
      </div>
      <div className="flex flex-col gap-3 py-5 sm:flex-row sm:items-center sm:gap-5">
        <div className="flex-1 min-w-0">
          <div className="text-sm font-bold text-text-primary">Streaming quality</div>
          <div className="text-xs text-text-secondary mt-0.5">
            Lower qualities use less data: about 256, 160 and 96 kbps. Starts with the next song. Saved on this device.
          </div>
        </div>
        <div className="flex-none">
          <Segmented options={QUALITY_OPTIONS} value={streamQuality} onChange={setStreamQuality} />
        </div>
      </div>
      <div className="flex flex-col gap-3 py-5 sm:flex-row sm:items-center sm:gap-5">
        <div className="flex-1 min-w-0">
          <div className="text-sm font-bold text-text-primary">Volume normalization</div>
          <div className="text-xs text-text-secondary mt-0.5">
            Play songs at a similar loudness, using the ReplayGain values in your files. Album keeps the differences
            between songs on the same album. iPhones and iPads ignore this. Saved on this device.
          </div>
        </div>
        <div className="flex-none">
          <Select
            label="Volume normalization"
            options={NORMALIZATION_OPTIONS}
            value={normalization}
            onChange={(v) => setNormalization(v as NormalizationMode)}
          />
        </div>
      </div>
      <EqualizerSettings />
    </div>
  )
}

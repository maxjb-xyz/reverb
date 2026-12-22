import { Button, Select, Toggle } from '../ui'
import { webAudioSupported } from '../../lib/audioMixer'
import { EQ_BANDS, EQ_MAX_DB, EQ_PRESETS, cleanGains, presetOf } from '../../lib/equalizer'
import { usePlayer } from '../../lib/playerStore'

const hz = (f: number) => (f >= 1000 ? `${f / 1000} kHz` : `${f} Hz`)
const db = (g: number) => `${g > 0 ? '+' : ''}${g} dB`

/** Equalizer switch, presets and bands. */
export function EqualizerSettings() {
  const eq = usePlayer((s) => s.equalizer)
  const setEqualizer = usePlayer((s) => s.setEqualizer)
  const supported = webAudioSupported()
  const preset = presetOf(eq.gains)
  const presets = EQ_PRESETS.map((p) => ({ value: p.id, label: p.label }))
  if (preset === 'custom') presets.push({ value: 'custom', label: 'Custom' })
  const setGains = (gains: number[]) => setEqualizer({ ...eq, gains })

  return (
    <div className="py-5">
      <div className="flex items-center gap-5">
        <div className="min-w-0 flex-1">
          <div className="text-sm font-bold text-text-primary">Equalizer</div>
          <div className="mt-0.5 text-xs text-text-secondary">
            {supported
              ? 'Shape the sound of this device. On an iPhone it can stop the music when the screen locks or you switch apps. After turning it off there, reload the page to undo that.'
              : 'This browser cannot run an equalizer.'}
          </div>
        </div>
        {supported && (
          <Toggle label="Equalizer" checked={eq.enabled} onChange={(enabled) => setEqualizer({ ...eq, enabled })} />
        )}
      </div>
      {supported && eq.enabled && (
        <div className="mt-4 space-y-4">
          <div className="flex items-center gap-3">
            <Select
              label="Equalizer preset"
              value={preset}
              options={presets}
              onChange={(id) => {
                const p = EQ_PRESETS.find((x) => x.id === id)
                if (p) setGains([...p.gains])
              }}
            />
            <Button size="sm" variant="ghost" disabled={preset === 'flat'} onClick={() => setGains(cleanGains([]))}>
              Reset
            </Button>
          </div>
          <div className="grid gap-x-8 gap-y-1 sm:grid-cols-2">
            {EQ_BANDS.map((f, i) => (
              <label key={f} className="flex h-9 items-center gap-3 text-xs text-text-secondary">
                <span className="w-12 flex-none">{hz(f)}</span>
                <input
                  type="range"
                  min={-EQ_MAX_DB}
                  max={EQ_MAX_DB}
                  step={1}
                  value={eq.gains[i]}
                  aria-label={hz(f)}
                  aria-valuetext={db(eq.gains[i])}
                  onChange={(e) => setGains(eq.gains.map((g, j) => (j === i ? Number(e.target.value) : g)))}
                  className="rvb-range h-1 min-w-0 flex-1 rounded-full bg-border-subtle focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                />
                <span className="w-12 flex-none text-right tabular-nums">{db(eq.gains[i])}</span>
              </label>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}

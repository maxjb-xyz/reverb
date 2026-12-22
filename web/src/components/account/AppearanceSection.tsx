import { Toggle } from '../ui'
import { AccentSwatches } from '../AccentSwatches'
import { useAppearance, useUpdateSettings } from '../../lib/settingsApi'

/** Appearance tab panel — accent color and dynamic-bg toggle. */
export function AppearanceSection() {
  const appearance = useAppearance()
  const updateSettings = useUpdateSettings()

  return (
    <div className="space-y-0 divide-y divide-border-subtle">
      {/* Accent color row */}
      <div className="flex items-start gap-5 py-5">
        <div className="flex-1 min-w-0">
          <div className="text-sm font-bold text-text-primary">Accent color</div>
          <div className="text-xs text-text-secondary mt-0.5">
            Tints buttons, highlights, progress and the player. Default is red — pick a preset or a
            custom hex.
          </div>
        </div>
        <div className="flex-none">
          <AccentSwatches />
        </div>
      </div>

      {/* Dynamic album background row */}
      <div className="flex items-center gap-5 py-5">
        <div className="flex-1 min-w-0">
          <div className="text-sm font-bold text-text-primary">Dynamic album background</div>
          <div className="text-xs text-text-secondary mt-0.5">
            Wash the background with the dominant color of the album that&apos;s playing.
          </div>
        </div>
        <div className="flex-none">
          <Toggle
            checked={appearance.data?.dynamicBackground ?? true}
            label="Dynamic album background"
            onChange={(v) => {
              updateSettings.mutate({ dynamicBackground: v })
            }}
          />
        </div>
      </div>
    </div>
  )
}

import { useState, type ReactNode } from 'react'
import { usePlayer } from '../../lib/playerStore'
import { useOffline } from '../../lib/offlineStore'
import { savePlaybackPrefs, usePlaybackPrefs, type PlaybackPrefs, type StreamQuality } from '../../lib/playbackPrefs'
import { formatBytes } from '../../lib/formatBytes'
import { Button, ConfirmDialog, Segmented, Select, Toggle } from '../ui'

const CROSSFADE_OPTIONS = [
  { value: 0, label: 'Off' },
  { value: 3000, label: '3 s' },
  { value: 6000, label: '6 s' },
  { value: 9000, label: '9 s' },
  { value: 12000, label: '12 s' },
]

const QUALITY_OPTIONS: { value: StreamQuality; label: string }[] = [
  { value: 'original', label: 'Original file' },
  { value: 'high', label: 'High (256 kbps)' },
  { value: 'normal', label: 'Normal (160 kbps)' },
  { value: 'low', label: 'Data saver (96 kbps)' },
]

function Row({ title, hint, children }: { title: string; hint: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex flex-col gap-3 py-5 sm:flex-row sm:items-center sm:gap-5">
      <div className="min-w-0 flex-1">
        <div className="text-sm font-bold text-text-primary">{title}</div>
        <div className="mt-0.5 text-xs text-text-secondary">{hint}</div>
      </div>
      {children && <div className="flex-none">{children}</div>}
    </div>
  )
}

/** Playback tab panel: settings for how this device plays music. */
export function PlaybackSection() {
  const crossfadeMs = usePlayer((s) => s.crossfadeMs)
  const setCrossfade = usePlayer((s) => s.setCrossfade)
  const prefs = usePlaybackPrefs()
  // A value saved by an older build may not be one of the steps; show the nearest.
  const selected = CROSSFADE_OPTIONS.reduce((best, o) =>
    Math.abs(o.value - crossfadeMs) < Math.abs(best.value - crossfadeMs) ? o : best,
  ).value
  const save = (change: Partial<PlaybackPrefs>) => savePlaybackPrefs({ ...usePlaybackPrefs.getState(), ...change })

  return (
    <div className="space-y-0 divide-y divide-border-subtle">
      <Row title="Crossfade" hint="Fade each song into the next. When off, songs follow each other with no pause. Saved on this device.">
        <Segmented options={CROSSFADE_OPTIONS} value={selected} onChange={setCrossfade} />
      </Row>
      <Row title="Same volume for all songs" hint="Evens out loud and quiet recordings. New songs are measured in the background.">
        <Toggle
          label="Same volume for all songs"
          checked={prefs.normalize}
          onChange={(normalize) => save({ normalize })}
        />
      </Row>
      <Row title="Autoplay" hint="Keep playing similar songs from your library when the queue ends.">
        <Toggle label="Autoplay" checked={prefs.autoplay} onChange={(autoplay) => save({ autoplay })} />
      </Row>
      <Row title="Streaming quality" hint="Lower settings use less mobile data. Applies from the next song, on this device only.">
        <Select label="Streaming quality" value={prefs.quality} options={QUALITY_OPTIONS} onChange={(v) => save({ quality: v as StreamQuality })} />
      </Row>
      <OfflineRows quality={prefs.offlineQuality} onQuality={(offlineQuality) => save({ offlineQuality })} />
    </div>
  )
}

function OfflineRows({ quality, onQuality }: { quality: StreamQuality; onQuality(q: StreamQuality): void }) {
  const supported = useOffline((s) => s.supported)
  const lists = useOffline((s) => s.lists)
  const saved = useOffline((s) => s.saved)
  const removeList = useOffline((s) => s.removeList)
  const clear = useOffline((s) => s.clear)
  const [confirming, setConfirming] = useState(false)

  if (!supported) {
    return (
      <Row
        title="Music on this device"
        hint="Saving music for offline listening needs a secure address. Open Reverb over https:// (for example behind a reverse proxy with a certificate) to use it."
      />
    )
  }
  const all = Object.values(lists)
  const songs = Object.keys(saved).length
  const bytes = Object.values(saved).reduce((a, b) => a + b, 0)
  return (
    <>
      <Row title="Offline quality" hint="For music you save from now on. Smaller files take less space.">
        <Select label="Offline quality" value={quality} options={QUALITY_OPTIONS} onChange={(v) => onQuality(v as StreamQuality)} />
      </Row>
      <div className="py-5">
        <div className="flex items-center gap-5">
          <div className="min-w-0 flex-1">
            <div className="text-sm font-bold text-text-primary">Music on this device</div>
            <div className="mt-0.5 text-xs text-text-secondary">
              {all.length === 0
                ? 'Nothing saved. Use the download arrow on an album, a playlist or Liked Songs.'
                : `${songs.toLocaleString()} ${songs === 1 ? 'song' : 'songs'}, ${formatBytes(bytes)}`}
            </div>
          </div>
          {all.length > 0 && <Button size="sm" variant="secondary" onClick={() => setConfirming(true)}>Remove all</Button>}
        </div>
        {all.length > 0 && (
          <ul className="mt-3 divide-y divide-border-subtle">
            {all.map((l) => (
              <li key={l.key} className="flex items-center gap-3 py-2">
                <span className="min-w-0 flex-1 truncate text-sm text-text-primary">{l.name}</span>
                <span className="text-xs tabular-nums text-text-secondary">
                  {l.trackIds.filter((id) => saved[id] !== undefined).length} of {l.trackIds.length}
                </span>
                <Button size="sm" variant="ghost" aria-label={`Remove ${l.name} from this device`} onClick={() => void removeList(l.key)}>Remove</Button>
              </li>
            ))}
          </ul>
        )}
      </div>
      <ConfirmDialog
        open={confirming}
        title="Remove all music from this device?"
        body="Everything stays in your library. You'll need a connection to play it."
        confirmLabel="Remove all"
        onCancel={() => setConfirming(false)}
        onConfirm={() => {
          setConfirming(false)
          void clear()
        }}
      />
    </>
  )
}

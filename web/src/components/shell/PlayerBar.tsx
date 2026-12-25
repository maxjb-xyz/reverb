/**
 * PlayerBar — desktop bottom player bar (Phase 3 Spotify-faithful rebuild).
 * Hidden below md; mobile uses MiniPlayer instead.
 *
 * Layout: 3-column grid (30 / 40 / 30) mirroring the mockup .player rule.
 *   Left   — Cover (opens the now-playing panel) + title/artist + like, not for me, menu
 *   Center — transport controls (shuffle/prev/play/next/repeat) + scrubber
 *   Right  — lyrics / queue / device / volume / mini / full icon buttons
 *
 * Wiring: usePlayer (playerStore) + useUI (uiStore). Keyboard shortcuts preserved
 * from the original PlayerBar (Space, Arrow{Left,Right}, Shift+Arrow{Left,Right}),
 * plus L (like), Q (queue) and M (mute).
 */
import { useEffect, useRef } from 'react'
import { useNavigate } from 'react-router-dom'
import { usePlayer } from '../../lib/playerStore'
import { useUI } from '../../lib/uiStore'
import { coverUrl, trackCoverUrl } from '../../lib/libraryApi'
import { formatDuration } from '../../lib/types'
import { useAlbumPalette } from '../../lib/useAlbumPalette'
import { playerTint } from '../../lib/palette'
import { Cover } from '../ui/Cover'
import { IconButton } from '../ui/IconButton'
import { DJControl } from '../dj/DJControl'
import { DevicePicker } from '../DevicePicker'
import { Icon } from '../ui/Icon'
import { Waveform } from '../ui/Waveform'
import { LikeButton } from '../LikeButton'
import { SleepTimerMenu } from '../SleepTimerMenu'
import { NotForMeMenu } from '../NotForMeMenu'
import { openTrackMenu } from '../../lib/trackMenuStore'
import { toggleLike } from '../../lib/likesStore'
import { useSeekDrag } from '../../lib/useSeekDrag'
import { ProgressRing } from '../ui/ProgressRing'
import { usePendingPlay } from '../../lib/pendingPlayStore'
import { usePeaks } from '../../lib/peaksApi'
import { useLyrics } from '../../lib/lyricsApi'

// ---------------------------------------------------------------------------
// SeekBar — thin 4 px track with a thumb that appears on hover, driven by
// position/duration from the player store. Click-to-seek updates seekMs.
// ---------------------------------------------------------------------------
function SeekBar() {
  const trackId = usePlayer((s) => s.current?.id)
  const currentTimeMs = usePlayer((s) => s.currentTimeMs)
  const durationMs = usePlayer((s) => s.durationMs)
  const bufferedMs = usePlayer((s) => s.bufferedMs)
  const seekMs = usePlayer((s) => s.seekMs)
  const peaks = usePeaks(trackId).data

  const reconnecting = usePlayer((s) => s.reconnecting)
  const { previewMs, handlers } = useSeekDrag(durationMs, seekMs)
  const shownMs = previewMs ?? currentTimeMs
  const pct = durationMs > 0 ? (shownMs / durationMs) * 100 : 0
  const bufPct = durationMs > 0 ? (bufferedMs / durationMs) * 100 : 0

  // Keyboard operability for the slider role — mirrors the global Arrow-seek
  // shortcuts (±5s) and adds Home/End to jump to the ends of the track.
  function onKeyDown(e: React.KeyboardEvent<HTMLDivElement>) {
    if (durationMs <= 0) return
    switch (e.key) {
      case 'ArrowRight':
      case 'ArrowUp':
        e.preventDefault()
        seekMs(Math.min(durationMs, currentTimeMs + 5000))
        break
      case 'ArrowLeft':
      case 'ArrowDown':
        e.preventDefault()
        seekMs(Math.max(0, currentTimeMs - 5000))
        break
      case 'Home':
        e.preventDefault()
        seekMs(0)
        break
      case 'End':
        e.preventDefault()
        seekMs(durationMs)
        break
    }
  }

  return (
    <div className="flex w-full max-w-[560px] items-center gap-2.5 text-xs text-text-muted">
      <span className="w-9 text-right tabular-nums">{formatDuration(shownMs)}</span>

      {/* Track rail */}
      <div
        role="slider"
        aria-label="Seek"
        aria-valuemin={0}
        aria-valuemax={durationMs}
        aria-valuenow={currentTimeMs}
        tabIndex={0}
        {...handlers}
        onKeyDown={onKeyDown}
        // Taller than the line it draws, so it is easy to grab.
        className="group flex h-4 flex-1 cursor-pointer touch-none select-none items-center rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
      >
        <div className={['relative h-1 w-full rounded-full', peaks?.length ? '' : 'bg-border-subtle', reconnecting ? 'animate-pulse' : ''].join(' ')}>
        {peaks?.length ? (
          <Waveform peaks={peaks} pct={pct} />
        ) : <>
          <div data-testid="flat-rail" className="pointer-events-none absolute inset-y-0 left-0 rounded-full bg-raised-hover" style={{ width: `${bufPct}%` }} />
          <div className="pointer-events-none absolute inset-y-0 left-0 rounded-full bg-text-primary group-hover:bg-accent" style={{ width: `${pct}%` }} />
          <div className="pointer-events-none absolute top-1/2 hidden h-3 w-3 -translate-x-1/2 -translate-y-1/2 rounded-full bg-text-primary group-hover:block" style={{ left: `${pct}%` }} />
        </>}
        </div>
      </div>

      <span className="w-9 tabular-nums">{formatDuration(durationMs)}</span>
    </div>
  )
}

// ---------------------------------------------------------------------------
// PlayerBar (exported)
// ---------------------------------------------------------------------------
export function PlayerBar() {
  const current = usePlayer((s) => s.current)
  const playing = usePlayer((s) => s.playing)
  const shuffle = usePlayer((s) => s.shuffle)
  const repeat = usePlayer((s) => s.repeat)
  const volume = usePlayer((s) => s.volume)
  const toggle = usePlayer((s) => s.toggle)
  const next = usePlayer((s) => s.next)
  const prev = usePlayer((s) => s.prev)
  const seekMs = usePlayer((s) => s.seekMs)
  const currentTimeMs = usePlayer((s) => s.currentTimeMs)
  const setVolume = usePlayer((s) => s.setVolume)
  const toggleShuffle = usePlayer((s) => s.toggleShuffle)
  const cycleRepeat = usePlayer((s) => s.cycleRepeat)

  const togglePanel = useUI((s) => s.togglePanel)
  const toggleCinema = useUI((s) => s.toggleCinema)
  const rightPanel = useUI((s) => s.rightPanel)
  const lyricsOpen = useUI((s) => s.lyricsOpen)
  const toggleLyrics = useUI((s) => s.toggleLyrics)
  const pending = usePendingPlay((s) => s.pending)
  const clearPending = usePendingPlay((s) => s.clear)
  const { data: lyricsData } = useLyrics(current)
  const hasLyrics = lyricsData != null

  const navigate = useNavigate()
  const previousVolume = useRef(volume || 1)

  useEffect(() => {
    if (volume > 0) previousVolume.current = volume
  }, [volume])

  function toggleMute() {
    if (volume > 0) {
      previousVolume.current = volume
      setVolume(0)
    } else {
      setVolume(previousVolume.current || 1)
    }
  }

  const muteRef = useRef(toggleMute)
  useEffect(() => { muteRef.current = toggleMute })

  const palette = useAlbumPalette(current ? trackCoverUrl(current, 80) : undefined)

  // Global keyboard shortcuts. Keep interactive controls in charge of their own
  // keys (notably the seek slider and menu buttons).
  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (!current) return
      const el = e.target as HTMLElement | null
      const inside = (selector: string) => el instanceof HTMLElement && !!el.closest(selector)
      // Letters mean nothing to buttons and rows, so they work with one focused.
      if (!e.ctrlKey && !e.metaKey && !e.altKey && !inside('input:not([type="range"]), textarea, select, [role="menu"], [role="dialog"], [contenteditable="true"]')) {
        const key = e.key.toLowerCase()
        if (key === 'l') return void toggleLike(current)
        if (key === 'q') return togglePanel('queue')
        if (key === 'm') return muteRef.current()
      }
      if (inside('input, textarea, select, button, [role], [contenteditable="true"]')) return
      if (e.code === 'Space') {
        e.preventDefault()
        toggle()
      } else if (e.key === 'ArrowRight' && e.shiftKey) {
        e.preventDefault()
        next()
      } else if (e.key === 'ArrowLeft' && e.shiftKey) {
        e.preventDefault()
        prev()
      } else if (e.key === 'ArrowRight') {
        e.preventDefault()
        seekMs(currentTimeMs + 5000)
      } else if (e.key === 'ArrowLeft') {
        e.preventDefault()
        seekMs(Math.max(0, currentTimeMs - 5000))
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [current, toggle, next, prev, seekMs, currentTimeMs, togglePanel])

  const coverSrc = current ? trackCoverUrl(current, 80) || undefined : undefined

  return (
    <div
      data-testid="player-bar"
      className={[
        'relative hidden h-20 md:grid',
        'grid-cols-[30%_40%_30%] items-center px-2',
        'border-t border-border-subtle bg-surface',
      ].join(' ')}
      // The bar stays dark; the album only lends a soft wash from the cover
      // side. A solid album-colour fill fought the rest of the UI and made
      // control contrast depend on the artwork.
      style={palette ? { backgroundImage: playerTint(palette.rgb) } : undefined}
    >

      {/* ── LEFT: cover + meta (hugs left; add-to-playlist control lands here) ─ */}
      <div className="relative z-10 flex items-center gap-3.5 pl-2">
        <button
          type="button"
          aria-label="Now playing view"
          title="Now playing view"
          aria-pressed={rightPanel === 'nowplaying'}
          disabled={!current}
          onClick={() => togglePanel('nowplaying')}
          className="flex-none rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
        >
          <Cover
            src={coverSrc ?? (pending?.coverArtId ? coverUrl(pending.coverArtId, 80) : undefined)}
            alt={current?.title ?? pending?.title ?? 'Nothing playing'}
            size={56}
            rounded="md"
            className="shadow-cover"
          />
        </button>
        <div className="min-w-0">
          <div className={['truncate text-sm font-semibold', 'text-text-primary', !current && pending ? 'opacity-70' : ''].filter(Boolean).join(' ')}>
            {current ? current.title : pending?.title ?? 'Nothing playing'}
          </div>
          {current?.artist && (current.artistExternalId || current.artistId) ? (
            <button
              type="button"
              onClick={() =>
                current.artistExternalId
                  ? navigate(`/artist/spotify/${current.artistExternalId}`)
                  : navigate(`/artist/library/${current.artistId}`)
              }
              className={['block max-w-full truncate text-left text-xs hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent', 'text-text-secondary hover:text-text-primary'].filter(Boolean).join(' ')}
            >
              {current.artist}
            </button>
          ) : (
            <div className={['truncate text-xs', 'text-text-secondary'].filter(Boolean).join(' ')}>
              {current?.artist ?? pending?.artist ?? ''}
            </div>
          )}
          {!current && pending && <div className={pending.failed ? 'text-xs text-error' : 'text-xs text-text-muted'}>{pending.failed ? 'Download failed' : 'Starts when ready'}</div>}
        </div>

        {!current && pending && (pending.failed ? <IconButton name="x" label="Dismiss" size="sm" onClick={() => clearPending(pending.jobId)} /> : <ProgressRing size={20} value={pending.progress} indeterminate={pending.progress < 0} />)}

        {current && (
          <div className="flex flex-none items-center gap-1">
            <LikeButton track={current} />
            <NotForMeMenu track={current} className="flex-none" />
            <IconButton
              name="more"
              label="More options"
              size="sm"
              onClick={(e) => openTrackMenu(e, {
                tracks: [current],
                artistTo: current.artistExternalId ? `/artist/spotify/${current.artistExternalId}` : undefined,
              })}
            />
          </div>
        )}
      </div>

      {/* ── CENTER: transport + scrubber ────────────────────────────────── */}
      <div className="relative z-10 flex flex-col items-center gap-2">
        {/* Transport row */}
        <div className="flex items-center gap-5">
          <IconButton
            name="shuffle"
            disabled={!current}
            label="Shuffle"
            active={shuffle}
            size="sm"
            onClick={toggleShuffle}
          />
          <IconButton
            name="prev"
            disabled={!current}
            label="Previous"
            size="sm"
            onClick={prev}
          />

          {/* Play/pause — white circle, Spotify style */}
          <button
            type="button"
            aria-label={playing ? 'Pause' : 'Play'}
            onClick={toggle}
            disabled={!current}
            className={[
              'inline-grid h-9 w-9 place-items-center rounded-full',
              'bg-text-primary text-surface',
              'transition-transform enabled:hover:scale-105 disabled:cursor-not-allowed disabled:opacity-40',
              'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
            ].join(' ')}
          >
            <Icon name={playing ? 'pause' : 'play'} className="h-[18px] w-[18px]" />
          </button>

          <IconButton
            name="next"
            disabled={!current}
            label="Next"
            size="sm"
            onClick={next}
          />
          <IconButton
            name="repeat"
            disabled={!current}
            label={`Repeat ${repeat}`}
            active={repeat !== 'off'}
            size="sm"
            onClick={cycleRepeat}
          />
        </div>

        {/* Scrubber */}
        <SeekBar />
      </div>

      {/* ── RIGHT: queue + volume ───────────────────────────────────────── */}
      <div className="relative z-10 flex items-center justify-end gap-3 pr-2">
        <DJControl />
        {current && hasLyrics && (
          <IconButton
            name="mic"
            label="Lyrics"
            active={lyricsOpen}
            size="sm"
            onClick={toggleLyrics}
          />
        )}
        <IconButton
          name="queue"
          label="Queue"
          active={rightPanel === 'queue'}
          size="sm"
          onClick={() => togglePanel('queue')}
        />
        {current && <SleepTimerMenu />}
        <DevicePicker />

        {/* Volume — icon + slider (styled thumb + accent fill in index.css) */}
        <div className="flex items-center gap-1.5">
          <IconButton
            name="vol"
            label={volume === 0 ? 'Unmute' : 'Mute'}
            size="sm"
            onClick={toggleMute}
          />
          <input
            type="range"
            min={0}
            max={1}
            step={0.01}
            value={volume}
            aria-label="Volume"
            onChange={(e) => setVolume(Number(e.target.value))}
            className="rvb-range h-1 w-24 rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
            style={{
              background: `linear-gradient(to right, rgb(var(--color-accent)) ${volume * 100}%, var(--border-subtle) ${volume * 100}%)`,
            }}
          />
        </div>
        <IconButton name="expand" label="Full screen" size="sm" onClick={toggleCinema} />
      </div>
    </div>
  )
}

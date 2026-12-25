import { Suspense, useEffect, useRef } from 'react'
import { Outlet, useLocation, useNavigationType } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { TopBar } from './shell/TopBar'
import { LibraryRail } from './shell/LibraryRail'
import { PlayerBar } from './shell/PlayerBar'
import { NowPlayingPanel } from './shell/NowPlayingPanel'
import { QueuePanel } from './queue/QueuePanel'
import { TrackMenuHost } from './TrackMenuHost'
import { OfflineBanner } from './OfflineBanner'
import { DownloadTray } from './DownloadTray'
import { MobileTabNav } from './MobileTabNav'
import { MiniPlayer } from './MiniPlayer'
import { NowPlayingOverlay } from './NowPlayingOverlay'
import { CinemaView } from './CinemaView'
import { LyricsView } from './lyrics/LyricsView'
import { CommandPalette } from './CommandPalette'
import { Toaster } from './ui/Toaster'
import { Skeleton } from './ui/Skeleton'
import { STICKY_SLOT_ID } from './ui/PageHero'
import { pageKey } from '../lib/pageKey'
import { useRealtime } from '../lib/realtimeWiring'
import { usePlayer, engine } from '../lib/playerStore'
import { useUI } from '../lib/uiStore'
import { useAlbumPalette } from '../lib/useAlbumPalette'
import { trackCoverUrl } from '../lib/libraryApi'
import { rgbToCss } from '../lib/palette'
import { startPlayTracker } from '../lib/playTracker'
import { startListenTracker } from '../lib/listenTracker'
import { startRadioRefill } from '../lib/radio'
import { startAutoplay } from '../lib/autoplay'
import { startLoudness } from '../lib/loudness'
import { usePlaybackPrefs } from '../lib/playbackPrefs'
import { startDJWatcher } from '../lib/dj'
import { startNowPlaying } from '../lib/nowPlaying'
import { startMediaSession } from '../lib/mediaSession'
import { recordPlay, updatePlay } from '../lib/playApi'
import { useToastStore } from '../lib/toastStore'

function RouteLoading() {
  return (
    <div className="space-y-6" aria-label="Loading page" aria-busy="true">
      <div className="space-y-2">
        <Skeleton className="h-7 w-40" />
        <Skeleton className="h-4 w-64 max-w-full" />
      </div>
      <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 lg:grid-cols-5">
        {Array.from({ length: 5 }).map((_, index) => (
          <div key={index} className="space-y-2">
            <Skeleton className="aspect-square w-full" />
            <Skeleton className="h-4 w-3/4" />
            <Skeleton className="h-3 w-1/2" />
          </div>
        ))}
      </div>
    </div>
  )
}

export function AppShell() {
  // One app-wide realtime WS (distinct from the SSE search stream): drives the
  // download store, TanStack invalidation, and play-when-ready auto-play.
  useRealtime()

  // One app-wide play tracker: scores qualified plays off the audio engine,
  // POSTs them to /api/v1/plays, then PATCHes the final listened time.  Starts once when AppShell mounts and cleans
  // up (unsubscribes) when it unmounts.
  const queryClient = useQueryClient()
  const pushToast = useToastStore((s) => s.push)
  useEffect(() => startPlayTracker(engine, async (input) => {
    try {
      const id = await recordPlay(input)
      await queryClient.invalidateQueries({ queryKey: ['stats'] })
      return id
    } catch {
      pushToast("Couldn't record this play. Check your connection and try again.", 'error')
      return null
    }
  }, {
    // Once the song ends, record how much of it was really heard. Quiet on
    // failure: the play itself is already counted.
    update: async (id, progress, keepalive) => {
      try {
        await updatePlay(id, progress, keepalive)
        if (!keepalive) await queryClient.invalidateQueries({ queryKey: ['stats'] })
      } catch {
        /* the play stays with the time heard when it was recorded */
      }
    },
  }), [pushToast, queryClient])
  // Taste signals: how every started track ended (finished / skipped / stopped).
  useEffect(() => startListenTracker(engine), [])
  useEffect(() => startRadioRefill(engine), [])
  useEffect(() => startAutoplay(engine, () => usePlaybackPrefs.getState().autoplay), [])
  const normalize = usePlaybackPrefs((s) => s.normalize)
  useEffect(() => {
    engine.setNormalize(normalize)
    if (normalize) return startLoudness(engine, () => true)
  }, [normalize])
  useEffect(() => startDJWatcher(engine), [])
  useEffect(() => startNowPlaying(engine), [])
  // Media keys go through the player store, so on a remote they control the
  // device that is playing rather than this tab's idle engine.
  useEffect(
    () =>
      startMediaSession({
        subscribe: (cb) => engine.subscribe(cb),
        play: () => usePlayer.getState().play(),
        pause: () => usePlayer.getState().pause(),
        next: () => usePlayer.getState().next(),
        prev: () => usePlayer.getState().prev(),
        seekMs: (ms) => usePlayer.getState().seekMs(ms),
      }),
    [],
  )

  // A new page starts at the top. Back/forward (POP) leaves the scroll alone.
  const location = useLocation()
  const navType = useNavigationType()
  const mainRef = useRef<HTMLElement>(null)
  const key = pageKey(location.pathname)
  useEffect(() => {
    if (navType !== 'POP') mainRef.current?.scrollTo?.({ top: 0 })
  }, [key, navType])

  const current = usePlayer((s) => s.current)
  const rightPanel = useUI((s) => s.rightPanel)
  const closePanel = useUI((s) => s.closePanel)
  const palette = useAlbumPalette(current ? trackCoverUrl(current, 80) : undefined)

  // Ambient dynamic background: a subtle gradient from the dominant color into
  // the token base. When no palette, leave the static dark base. NOT blur-over-art.
  const ambient = palette
    ? {
        background: `radial-gradient(120% 120% at 50% 0%, ${rgbToCss(palette.rgb, 0.22)} 0%, var(--bg-base) 60%)`,
      }
    : undefined

  // Whether the right column is open (a desktop column or an overlay at mid-widths)
  const rightOpen = rightPanel !== null

  useEffect(() => {
    if (!rightOpen) return
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === 'Escape') closePanel()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [rightOpen, closePanel])

  return (
    <div
      data-testid="app-shell-root"
      className="grid h-full grid-cols-[minmax(0,1fr)] grid-rows-[64px_minmax(0,1fr)_auto] bg-canvas gap-2 p-2"
      style={ambient}
    >
      {/* ── Row 1: TopBar ────────────────────────────────────────────── */}
      <TopBar />

      {/* ── Row 2: Middle three-pane ─────────────────────────────────── */}
      {/*
        Desktop ≥1200px: three columns [LibraryRail | main | RightPanel]
        Mid 900–1200px:  two columns [LibraryRail | main], right panel overlays
        Mobile <md:      single column, LibraryRail hidden
      */}
      <div
        className={[
          'relative flex min-h-0 gap-2',
          // LibraryRail is always rendered; hidden on mobile via its own class.
        ].join(' ')}
      >
        {/* Left rail — hidden on mobile */}
        <div className="hidden md:block md:w-64 xl:w-80 flex-none min-h-0">
          <LibraryRail />
        </div>

        {/* Center main content — bg-surface rounded card that scrolls */}
        <main ref={mainRef} className="rvb-panel flex-1 min-h-0 overflow-auto bg-surface rounded-lg relative">
          {/* Zero-height sticky slot: pages portal their compact header bar here. */}
          <div id={STICKY_SLOT_ID} className="sticky top-0 z-30 h-0" />
          <OfflineBanner />
          <div key={key} data-testid="page" className="rvb-page px-4 py-5 sm:px-6 sm:py-6 lg:px-8">
            <Suspense fallback={<RouteLoading />}>
              <Outlet />
            </Suspense>
          </div>
        </main>

        {/* Right column — desktop: occupies a column at xl+; mid: overlay; absent when null */}
        {rightOpen && (
          <>
            <button
              type="button"
              aria-label="Close side panel"
              onClick={closePanel}
              className="absolute inset-0 z-10 hidden bg-black/30 lg:block xl:hidden"
            />
          <div
            data-testid="right-panel-column"
            className={[
              // At xl+ (≥1200px): static column
              'xl:relative xl:inset-auto xl:z-auto xl:block xl:w-80 xl:flex-none xl:min-h-0',
              // Below xl (900–1200px): fixed overlay, positioned over main content
              'absolute inset-y-0 right-0 z-20 w-80',
              'animate-slide-in-right',
            ].join(' ')}
          >
            {rightPanel === 'nowplaying' && <NowPlayingPanel />}
            {rightPanel === 'queue' && <QueuePanel />}
            {rightPanel === 'downloads' && <DownloadTray />}
          </div>
          </>
        )}
      </div>

      {/* ── Row 3: PlayerBar (desktop only) ──────────────────────────── */}
      <PlayerBar />

      {/* ── Mobile chrome (< md): MiniPlayer + MobileTabNav ─────────── */}
      {/* MiniPlayer sits above the tab nav; NowPlayingOverlay is full-screen. */}
      <MiniPlayer />
      <MobileTabNav />
      <NowPlayingOverlay />
      <CinemaView />
      <LyricsView />
      <CommandPalette />
      <TrackMenuHost />
      <Toaster />
    </div>
  )
}

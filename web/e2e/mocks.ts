import type { Page, Route, WebSocketRoute } from '@playwright/test'

// One external track that is NOT in the library yet (match.status = not_in_library).
export const externalTrack = {
  source: 'spotify',
  externalId: 'ext-1',
  title: 'Test Anthem',
  artist: 'Mock Artist',
  album: 'Mock Album',
  durationMs: 200_000,
  isrc: 'TESTISRC0001',
  type: 'track' as const,
  match: { status: 'not_in_library' as const, libraryTrackId: '', method: 'none' as const, confidence: 0 },
}

// The library track id the completed download resolves to (flips the row).
export const libraryTrackId = 'lib-track-1'

// The queued job returned by POST /downloads.
function queuedJob() {
  return {
    id: 'job-1',
    dedupKey: `isrc:${externalTrack.isrc.toLowerCase()}`,
    status: 'queued',
    progress: 0,
    downloaderName: 'spotdl',
    priority: 0,
    attempts: 0,
    source: externalTrack.source,
    externalId: externalTrack.externalId,
    artist: externalTrack.artist,
    title: externalTrack.title,
    album: externalTrack.album,
    isrc: externalTrack.isrc,
    playWhenReady: false,
    createdAt: Date.now() / 1000,
    startedAt: 0,
    finishedAt: 0,
  }
}

// The completed job (after the WS download.complete frame) — resolves to a library track.
function completedJob() {
  return { ...queuedJob(), status: 'completed', progress: 100, libraryTrackId, finishedAt: Date.now() / 1000 }
}

// downloadState is the single source of truth for the mocked download list. GET
// /downloads serves it so the realtime onOpen RESYNC is always consistent with the
// POST + the WS completion. Without this, the one resync (getDownloads) can resolve
// AFTER ws.complete() and setAll([]) would wipe the completed job — flipping the row
// back out of the library mid-test. Mutated by POST /downloads and by ws.complete().
const downloadState: { jobs: ReturnType<typeof queuedJob>[] } = { jobs: [] }

// The full owner/admin `/me` payload (the shape App.tsx + the capability gates
// expect: { id, username, roleId, roleName, isOwner, capabilities[] }). The mocked
// authenticated session is a full-capability owner so every existing affordance
// (download buttons, Admin nav) renders exactly as before the auth gating landed.
export const ownerMe = {
  id: 'user-owner',
  username: 'owner',
  roleId: 'role-admin',
  roleName: 'Admin',
  isOwner: true,
  capabilities: [
    'is_admin',
    'can_manage_users',
    'can_manage_library',
    'auto_approve',
    'request',
    'can_create_playlists',
  ],
  createdAt: 1700000000,
}

// installApiMocks intercepts every /api/v1/* HTTP call. `authed` is a mutable box
// so the session flips to authenticated after login (the app probes /setup/status
// then /me on load; after POST /auth/login the spec re-navigates so the next probe
// sees the authed session). `me` overrides the authenticated /me payload (defaults
// to the full owner) — the multi-user spec passes a non-admin / no-download user.
export async function installApiMocks(
  page: Page,
  authed: { value: boolean },
  opts: { me?: typeof ownerMe; setupRequired?: boolean } = {},
) {
  downloadState.jobs = [] // reset per test
  // E2E asserts player state, not the browser's codec support. Prevent an empty
  // mock stream from asynchronously rejecting playback and flipping the engine
  // back to paused after the UI has handled a play action.
  await page.addInitScript(() => {
    const paused = new WeakMap<HTMLMediaElement, boolean>()
    const src = new WeakMap<HTMLMediaElement, string>()
    Object.defineProperty(HTMLMediaElement.prototype, 'src', {
      configurable: true,
      get(this: HTMLMediaElement) { return src.get(this) ?? '' },
      set(this: HTMLMediaElement, value: string) { src.set(this, value) },
    })
    Object.defineProperty(HTMLMediaElement.prototype, 'load', {
      configurable: true,
      value() {},
    })
    Object.defineProperty(HTMLMediaElement.prototype, 'paused', {
      configurable: true,
      get(this: HTMLMediaElement) { return paused.get(this) ?? true },
    })
    Object.defineProperty(HTMLMediaElement.prototype, 'play', {
      configurable: true,
      value(this: HTMLMediaElement) {
        paused.set(this, false)
        this.dispatchEvent(new Event('play'))
        return Promise.resolve()
      },
    })
    Object.defineProperty(HTMLMediaElement.prototype, 'pause', {
      configurable: true,
      value(this: HTMLMediaElement) {
        paused.set(this, true)
        this.dispatchEvent(new Event('pause'))
      },
    })
  })
  const me = opts.me ?? ownerMe
  const setupRequired = opts.setupRequired ?? false
  await page.route('**/api/v1/setup/status', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ setupRequired }) }),
  )

  // /me — the full Me shape when authed (App.tsx gates the shell on it being set
  // and the capability gates read its `capabilities`), else a 401.
  await page.route('**/api/v1/me', (route: Route) =>
    authed.value
      ? route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) })
      : route.fulfill({ status: 401, contentType: 'application/json', body: JSON.stringify({ error: 'unauthorized' }) }),
  )

  // Login screen probes this on mount to decide whether to show the "Create an
  // account" link. The existing specs don't exercise signup, so disable both.
  await page.route('**/api/v1/auth/registration-status', (route: Route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ signupEnabled: false, invitesEnabled: false }),
    }),
  )

  await page.route('**/api/v1/auth/login', (route: Route) => {
    authed.value = true
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) })
  })

  await page.route('**/api/v1/auth/logout', (route: Route) => {
    authed.value = false
    return route.fulfill({ status: 200, contentType: 'application/json', body: '' })
  })

  // Everywhere search SSE. A finite text/event-stream body delivers the data: frame
  // to onmessage, then the stream ends. A browser EventSource treats that end as a
  // dropped connection and reconnects — and under Playwright's route.fulfill that
  // reconnect can happen in a tight loop, re-dispatching the envelope and churning
  // the result rows (detaching them mid-click). We serve the real envelope ONCE,
  // then answer every reconnect with HTTP 204, which per the EventSource spec tells
  // the client to STOP reconnecting — so the rows settle and stay clickable.
  // (Production correctness is handled separately: SearchStream.onerror closes the
  // one-shot stream so the real server's normal close never triggers a reconnect.)
  // Do NOT switch to a hanging body — onmessage would never fire under fulfill.
  let everywhereServed = false
  await page.route('**/api/v1/search/everywhere**', (route: Route) => {
    if (everywhereServed) {
      return route.fulfill({ status: 204, body: '' })
    }
    everywhereServed = true
    const envelope = { source: 'spotify', status: 'ok', results: [externalTrack] }
    const body = `data: ${JSON.stringify(envelope)}\n\n`
    return route.fulfill({ status: 200, contentType: 'text/event-stream', body })
  })

  // Library search (library mode) — empty; the spec uses Everywhere mode.
  await page.route('**/api/v1/library/search**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ tracks: [], albums: [], artists: [] }) }),
  )

  // /downloads is STATEFUL via downloadState so the realtime onOpen resync stays
  // consistent with the POST + WS completion. GET starts empty (row shows a visible
  // Download button). POST enqueues the queued job. ws.complete() later sets the
  // state to the completed job AND sends the WS frame, so even if the single resync
  // resolves after completion it returns [completed] — never wiping the flip.
  await page.route('**/api/v1/downloads', (route: Route) => {
    if (route.request().method() === 'POST') {
      downloadState.jobs = [queuedJob()]
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(queuedJob()) })
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(downloadState.jobs) })
  })

  // Adapters list — one enabled spotDL downloader so DownloadAction shows the
  // Download button (without this it falls through to the "No downloader" badge).
  await page.route('**/api/v1/adapters', (route: Route) => {
    if (route.request().method() === 'GET') {
      const adapters = [
        {
          id: 'spotdl-1',
          type: 'downloader',
          name: 'spotdl',
          enabled: true,
          priority: 0,
          config: {},
          capabilities: [],
        },
      ]
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(adapters) })
    }
    return route.continue()
  })


  // Stream proxy → tiny audio body so the <audio> src resolves (no real media).
  await page.route('**/api/v1/stream/**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'audio/mpeg', body: '' }),
  )

  // Cover proxy → 1x1 transparent png-ish bytes (never actually displayed in assertions).
  await page.route('**/api/v1/cover/**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'image/png', body: '' }),
  )

  // Default notifications endpoint — empty list so the NotificationBell (present on
  // every page via TopBar) hydrates without error. Individual specs OVERRIDE this by
  // registering their own handler AFTER installApiMocks (Playwright matches
  // most-recently-registered-first).
  await page.route('**/api/v1/notifications/read', (route: Route) => {
    if (route.request().method() === 'POST') {
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ unread: 0 }) })
    }
    return route.continue()
  })

  await page.route('**/api/v1/notifications', (route: Route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ notifications: [], unread: 0 }),
    }),
  )

  // Likes: nothing liked. Every heart asks the lookup; the rail asks for a count.
  await page.route('**/api/v1/likes**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: [], nextCursor: '', total: 0 }) }),
  )
  await page.route('**/api/v1/likes/lookup', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ liked: {} }) }),
  )

  // Default listening-history/stats endpoints (SP3-3a). The playTracker POSTs
  // /plays from the AppShell on every page, Home fetches /stats/recent for its
  // "Jump back in" carousel, and the Artist page fetches /stats/entity — so these
  // must resolve without error on every page. Specs that exercise the /stats
  // dashboard OVERRIDE these by registering their own handlers AFTER
  // installApiMocks (Playwright matches most-recently-registered-first).
  await page.route('**/api/v1/plays', (route: Route) => route.fulfill({ status: 204, body: '' }))
  // The outbox sends plays and listens in batches and needs a result per item.
  await page.route(/\/api\/v1\/(plays|listens)\/batch$/, (route: Route) => {
    const { items } = route.request().postDataJSON() as { items: { clientId: string }[] }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        results: items.map((it, index) => ({ index, clientId: it.clientId, status: 'recorded', id: `srv-${index}` })),
      }),
    })
  })
  await page.route('**/api/v1/stats/recent**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) }),
  )
  await page.route('**/api/v1/stats/entity**', (route: Route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ Plays: 0, MsPlayed: 0, FirstPlayed: 0, LastPlayed: 0, TopTracks: [] }),
    }),
  )

  // Followed artists: Home asks for their new releases, the Artist page whether
  // the artist is followed, Library for the list. Nobody is followed by default.
  await page.route('**/api/v1/following**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ artists: [], total: 0 }) }),
  )
  await page.route('**/api/v1/following/status**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ following: false }) }),
  )
  await page.route('**/api/v1/following/releases**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ releases: [] }) }),
  )
  await page.route('**/api/v1/following/prefs', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ notify: true }) }),
  )

  // Default Last.fm scrobbling endpoints (SP3-3b). The now-playing tracker POSTs
  // /scrobble/nowplaying on track change (AppShell, every page), and the Account
  // Integrations section fetches /scrobble/links. Default to "not configured" so no
  // page errors; specs that exercise the Integrations flow OVERRIDE these after
  // installApiMocks. Scrobbling is fire-and-forget — these never affect playback.
  await page.route('**/api/v1/scrobble/nowplaying', (route: Route) => route.fulfill({ status: 204, body: '' }))
  await page.route('**/api/v1/scrobble/links', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ configured: false, links: [] }) }),
  )
  await page.route('**/api/v1/admin/integrations/lastfm', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ apiKey: '', apiSecretSet: false }) }),
  )
}

// ─────────────────────────────────────────────────────────────────────────────
// Completeness flow mocks (Task 19): artist coverage → partial album → download
// the one missing track → it flips owned → a library playlist plays.
//
// These live alongside the core-loop mocks but keep their OWN state (a separate
// download state + a stateful album detail) so they never touch the core-loop
// `downloadState`. installCompletenessMocks is registered AFTER installApiMocks,
// and Playwright matches routes most-recently-registered-first, so the
// completeness `**/api/v1/downloads` handler wins for this spec.
// ─────────────────────────────────────────────────────────────────────────────

// The library track id the completed missing-track download resolves to.
export const missingLibraryTrackId = 'lib-track-miss-1'

// The owned track already in the library (track 1 of the album / playlist track).
function ownedLibraryTrack() {
  return {
    id: 'lib-owned-1',
    title: 'Owned Song',
    artist: 'Mock Artist',
    durationMs: 200_000,
    album: 'Mock Album',
    albumId: 'al-1',
    artistId: 'art-1',
    coverArtId: '',
    trackNumber: 1,
    discNumber: 1,
    bitRate: 0,
    suffix: '',
    contentType: '',
  }
}

// ArtistDetail with one album (partial coverage delivered via the SSE stream).
function artistDetail() {
  return {
    source: 'spotify',
    id: 'art-1',
    name: 'Mock Artist',
    resolved: true,
    albums: [
      {
        source: 'spotify',
        externalId: 'al-1',
        name: 'Mock Album',
        year: 2020,
        kind: 'album',
        totalTracks: 2,
        coverUrl: '',
      },
    ],
  }
}

// The partial AlbumDetail: track 1 owned (full), track 2 missing (none).
function albumDetailPartial() {
  return {
    source: 'spotify',
    id: 'al-1',
    name: 'Mock Album',
    artist: 'Mock Artist',
    year: 2020,
    totalCount: 2,
    ownedCount: 1,
    tracks: [
      {
        state: 'full',
        libraryTrack: ownedLibraryTrack(),
        title: 'Owned Song',
        artist: 'Mock Artist',
        trackNumber: 1,
        durationMs: 200_000,
      },
      {
        state: 'none',
        externalRef: {
          source: 'spotify',
          externalId: 'ext-miss-1',
          title: 'Missing Song',
          durationMs: 180_000,
        },
        title: 'Missing Song',
        artist: 'Mock Artist',
        trackNumber: 2,
        durationMs: 180_000,
      },
    ],
  }
}

// The full AlbumDetail after the missing track has been downloaded: BOTH tracks
// owned. Re-navigating to the album returns this — proving the persistent flip.
function albumDetailFull() {
  return {
    source: 'spotify',
    id: 'al-1',
    name: 'Mock Album',
    artist: 'Mock Artist',
    year: 2020,
    totalCount: 2,
    ownedCount: 2,
    tracks: [
      {
        state: 'full',
        libraryTrack: ownedLibraryTrack(),
        title: 'Owned Song',
        artist: 'Mock Artist',
        trackNumber: 1,
        durationMs: 200_000,
      },
      {
        state: 'full',
        libraryTrack: {
          id: missingLibraryTrackId,
          title: 'Missing Song',
          artist: 'Mock Artist',
          durationMs: 180_000,
          album: 'Mock Album',
          albumId: 'al-1',
          artistId: 'art-1',
          coverArtId: '',
          trackNumber: 2,
          discNumber: 1,
          bitRate: 0,
          suffix: '',
          contentType: '',
        },
        title: 'Missing Song',
        artist: 'Mock Artist',
        trackNumber: 2,
        durationMs: 180_000,
      },
    ],
  }
}

// The queued / completed missing-track download jobs (own externalId so the album
// row's DownloadAction.byExternal('spotify','ext-miss-1') matches it).
function missingQueuedJob() {
  return {
    id: 'job-miss-1',
    dedupKey: 'ext:spotify:ext-miss-1',
    status: 'queued',
    progress: 0,
    downloaderName: 'spotdl',
    priority: 0,
    attempts: 0,
    source: 'spotify',
    externalId: 'ext-miss-1',
    artist: 'Mock Artist',
    title: 'Missing Song',
    album: 'Mock Album',
    playWhenReady: false,
    createdAt: Date.now() / 1000,
    startedAt: 0,
    finishedAt: 0,
  }
}

function missingCompletedJob() {
  return {
    ...missingQueuedJob(),
    status: 'completed',
    progress: 100,
    libraryTrackId: missingLibraryTrackId,
    finishedAt: Date.now() / 1000,
  }
}

// CompletenessControl lets the spec flip the album mock to its all-owned state
// (for the persistent re-navigation assertion).
export type CompletenessControl = { setAlbumFull: () => void }

// Per-test state for the completeness flow, isolated from the core-loop
// `downloadState`.
type CompletenessState = {
  albumFull: boolean
  downloads: ReturnType<typeof missingQueuedJob>[]
}

export async function installCompletenessMocks(page: Page): Promise<CompletenessControl> {
  const state: CompletenessState = { albumFull: false, downloads: [] }

  // ArtistDetail.
  await page.route('**/api/v1/artist/spotify/art-1', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(artistDetail()) }),
  )

  // Coverage SSE — served-once-then-204 (mirrors the everywhere search mock): one
  // partial coverage frame for al-1, then 204 on every EventSource reconnect so the
  // browser stops reconnecting and the chip settles. (CoverageStream.onerror also
  // closes the one-shot stream in production.)
  let coverageServed = false
  await page.route('**/api/v1/artist/spotify/art-1/coverage', (route: Route) => {
    if (coverageServed) return route.fulfill({ status: 204, body: '' })
    coverageServed = true
    const frame = {
      source: 'spotify',
      externalAlbumId: 'al-1',
      state: 'partial',
      ownedCount: 1,
      totalCount: 2,
      libraryAlbumId: '',
      missingTracks: [
        { source: 'spotify', externalId: 'ext-miss-1', title: 'Missing Song', durationMs: 180_000 },
      ],
    }
    const body = `data: ${JSON.stringify(frame)}\n\n`
    return route.fulfill({ status: 200, contentType: 'text/event-stream', body })
  })

  // AlbumDetail — STATEFUL: partial until setAlbumFull() flips it to all-owned.
  await page.route('**/api/v1/album/spotify/al-1', (route: Route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(state.albumFull ? albumDetailFull() : albumDetailPartial()),
    }),
  )

  // /downloads — STATEFUL for the missing-track job (own state; does NOT touch the
  // core-loop downloadState). GET starts empty (row shows Download). POST enqueues
  // the queued missing job. completeMissing() (WS) flips it to completed so the
  // polling-fallback resync / onOpen resync stay consistent.
  await page.route('**/api/v1/downloads', (route: Route) => {
    if (route.request().method() === 'POST') {
      state.downloads = [missingQueuedJob()]
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(missingQueuedJob()) })
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(state.downloads) })
  })

  // Managed playlist "pl-1" — serve the detail from the playlists endpoint.
  await page.route('**/api/v1/playlists/pl-1', (route: Route) => {
    const owned = ownedLibraryTrack()
    const track = {
      state: 'full' as const,
      libraryTrack: owned,
      title: owned.title,
      artist: owned.artist,
      album: owned.album,
      trackNumber: owned.trackNumber,
      durationMs: owned.durationMs,
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        id: 'pl-1',
        name: 'Chill Mix',
        source: 'local',
        externalId: 'pl-1',
        coverUrl: '',
        syncEnabled: false,
        syncIntervalSec: 0,
        autoDownload: false,
        lastSyncedAt: 0,
        trackCount: 1,
        ownedCount: 1,
        totalCount: 1,
        tracks: [track],
      }),
    })
  })

  // Expose the completion state to the WS trigger via a shared closure module-level
  // ref so installCompletenessWsMock can flip `state.downloads`.
  completenessStateRef = state
  return { setAlbumFull: () => { state.albumFull = true } }
}

// Module-level ref so the completeness WS trigger can reflect the completion in the
// completeness download state (mirrors how installWsMock reflects into downloadState).
let completenessStateRef: CompletenessState | null = null

// installCompletenessWsMock mirrors installWsMock but fires the completion frame for
// the MISSING-TRACK job (job-miss-1 / ext-miss-1 → missingLibraryTrackId), and
// reflects it into the completeness download state.
export async function installCompletenessWsMock(page: Page): Promise<WsTrigger> {
  let capturedWs: WebSocketRoute | null = null

  await page.routeWebSocket('**/api/v1/ws', (ws: WebSocketRoute) => {
    capturedWs = ws
  })

  return {
    complete: () =>
      new Promise<void>((resolve, reject) => {
        const deadline = Date.now() + 5000
        const poll = () => {
          if (capturedWs) {
            if (completenessStateRef) completenessStateRef.downloads = [missingCompletedJob()]
            const frame = {
              type: 'download.complete',
              payload: {
                jobId: 'job-miss-1',
                dedupKey: 'ext:spotify:ext-miss-1',
                status: 'completed',
                progress: 100,
                source: 'spotify',
                externalId: 'ext-miss-1',
                libraryTrackId: missingLibraryTrackId,
              },
            }
            capturedWs.send(JSON.stringify(frame))
            resolve()
          } else if (Date.now() > deadline) {
            reject(new Error('installCompletenessWsMock: WebSocket never opened within 5 s'))
          } else {
            setTimeout(poll, 20)
          }
        }
        poll()
      }),
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Playlist-sync flow mocks (Task 10): import a Spotify playlist → land on the
// synced playlist page (1 owned + 1 missing) → download the one missing track →
// WS complete flips it owned (live) → "Sync now" surfaces an added 3rd track.
//
// Fully ISOLATED state: a private closure `state` object + a separate module-level
// ref (playlistSyncStateRef) for the WS trigger. Does NOT touch the core-loop
// `downloadState` nor the completeness `completenessStateRef`. installPlaylistSyncMocks
// is registered AFTER installApiMocks so its `**/api/v1/downloads` handler (and the
// synced-playlists routes) win for this spec (most-recently-registered-first).
// ─────────────────────────────────────────────────────────────────────────────

// The library track id the completed missing-track download resolves to.
export const syncMissingLibraryTrackId = 'lib-track-sp-miss-1'

// The owned library track (track 1 of the synced playlist).
function syncOwnedLibraryTrack() {
  return {
    id: 'lib-sp-owned-1',
    title: 'Synced Owned Song',
    artist: 'Mock Artist',
    durationMs: 200_000,
    album: 'My Mix',
    albumId: '',
    artistId: '',
    coverArtId: '',
    trackNumber: 1,
    discNumber: 1,
    bitRate: 0,
    suffix: '',
    contentType: '',
  }
}

// The library track the missing row resolves to once downloaded.
function syncMissingLibraryTrack() {
  return {
    id: syncMissingLibraryTrackId,
    title: 'Synced Missing Song',
    artist: 'Mock Artist',
    durationMs: 180_000,
    album: 'My Mix',
    albumId: '',
    artistId: '',
    coverArtId: '',
    trackNumber: 2,
    discNumber: 1,
    bitRate: 0,
    suffix: '',
    contentType: '',
  }
}

// The owned track row (state:full + libraryTrack).
function syncOwnedTrack() {
  return {
    state: 'full' as const,
    libraryTrack: syncOwnedLibraryTrack(),
    title: 'Synced Owned Song',
    artist: 'Mock Artist',
    trackNumber: 1,
    durationMs: 200_000,
  }
}

// The missing track row (state:none + externalRef ext-sp-miss-1).
function syncMissingTrack() {
  return {
    state: 'none' as const,
    externalRef: {
      source: 'spotify',
      externalId: 'ext-sp-miss-1',
      title: 'Synced Missing Song',
      artist: 'Mock Artist',
      durationMs: 180_000,
    },
    title: 'Synced Missing Song',
    artist: 'Mock Artist',
    trackNumber: 2,
    durationMs: 180_000,
  }
}

// The missing track AFTER download: now owned (state:full + libraryTrack).
function syncMissingNowOwnedTrack() {
  return {
    state: 'full' as const,
    libraryTrack: syncMissingLibraryTrack(),
    title: 'Synced Missing Song',
    artist: 'Mock Artist',
    trackNumber: 2,
    durationMs: 180_000,
  }
}

// The 3rd track surfaced AFTER a "Sync now" (a newly-added missing track).
function syncAddedTrack() {
  return {
    state: 'none' as const,
    externalRef: {
      source: 'spotify',
      externalId: 'ext-sp-added-1',
      title: 'Synced Added Song',
      artist: 'Mock Artist',
      durationMs: 210_000,
    },
    title: 'Synced Added Song',
    artist: 'Mock Artist',
    trackNumber: 3,
    durationMs: 210_000,
  }
}

// Common synced-playlist fields (id sp1, name "My Mix").
function syncBase() {
  return {
    id: 'sp1',
    source: 'spotify',
    externalId: 'ext-pl-1',
    name: 'My Mix',
    coverUrl: '',
    syncEnabled: false,
    syncIntervalSec: 0,
    autoDownload: false,
    lastSyncedAt: 0,
  }
}

// The SyncedPlaylistDetail, computed from the per-test state flags:
//   missingOwned → the missing track flips to owned (ownedCount +1)
//   synced       → a 3rd (added) track appears in the list (totalCount +1)
type PlaylistSyncState = { missingOwned: boolean; synced: boolean }

function syncDetail(state: PlaylistSyncState) {
  const tracks = [
    syncOwnedTrack(),
    state.missingOwned ? syncMissingNowOwnedTrack() : syncMissingTrack(),
  ]
  if (state.synced) tracks.push(syncAddedTrack())
  const ownedCount = tracks.filter((t) => t.state === 'full').length
  return { ...syncBase(), ownedCount, totalCount: tracks.length, trackCount: tracks.length, tracks }
}

function syncSummary(state: PlaylistSyncState) {
  const detail = syncDetail(state)
  return { ...syncBase(), trackCount: detail.totalCount }
}

// The queued / completed missing-track download jobs (own externalId so the
// synced-playlist row's DownloadAction.byExternal('spotify','ext-sp-miss-1') matches).
function syncMissingQueuedJob() {
  return {
    id: 'job-sp-miss-1',
    dedupKey: 'ext:spotify:ext-sp-miss-1',
    status: 'queued',
    progress: 0,
    downloaderName: 'spotdl',
    priority: 0,
    attempts: 0,
    source: 'spotify',
    externalId: 'ext-sp-miss-1',
    artist: 'Mock Artist',
    title: 'Synced Missing Song',
    album: 'My Mix',
    playWhenReady: false,
    createdAt: Date.now() / 1000,
    startedAt: 0,
    finishedAt: 0,
  }
}

function syncMissingCompletedJob() {
  return {
    ...syncMissingQueuedJob(),
    status: 'completed',
    progress: 100,
    libraryTrackId: syncMissingLibraryTrackId,
    finishedAt: Date.now() / 1000,
  }
}

// Per-test state, isolated from the core-loop + completeness states.
type FullPlaylistSyncState = PlaylistSyncState & {
  downloads: ReturnType<typeof syncMissingQueuedJob>[]
}

export async function installPlaylistSyncMocks(page: Page): Promise<void> {
  const state: FullPlaylistSyncState = { missingOwned: false, synced: false, downloads: [] }

  // POST /playlists/import-synced (import) → the initial 1-owned-1-missing detail.
  await page.route('**/api/v1/playlists/import-synced', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(syncDetail(state)) }),
  )

  // GET /playlists (list) → [summary of sp1].
  await page.route('**/api/v1/playlists', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([syncSummary(state)]) }),
  )

  // GET /playlists/sp1 → STATEFUL detail (reflects missingOwned + synced).
  // POST /playlists/sp1/sync → flip `synced` (next GET includes the 3rd track).
  // POST /playlists/sp1/download-missing → enqueue the missing job (header CTA).
  await page.route('**/api/v1/playlists/sp1/sync', (route: Route) => {
    state.synced = true
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(syncDetail(state)) })
  })

  await page.route('**/api/v1/playlists/sp1/download-missing', (route: Route) => {
    state.downloads = [syncMissingQueuedJob()]
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([syncMissingQueuedJob()]) })
  })

  await page.route('**/api/v1/playlists/sp1', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(syncDetail(state)) }),
  )

  // /downloads — STATEFUL for the per-row missing-track download (own state; does
  // NOT touch the core-loop downloadState). GET starts empty (row shows Download).
  // POST enqueues the queued missing job. ws.complete() flips it to completed AND
  // flips state.missingOwned so a re-fetched detail also shows it owned.
  await page.route('**/api/v1/downloads', (route: Route) => {
    if (route.request().method() === 'POST') {
      state.downloads = [syncMissingQueuedJob()]
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(syncMissingQueuedJob()) })
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(state.downloads) })
  })

  // Library lists empty (the Library page renders Albums/Artists/Playlists tabs +
  // the synced list above; the spec drives the Playlists tab to reach Import).
  await page.route('**/api/v1/library/albums**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) }),
  )
  await page.route('**/api/v1/library/artists**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) }),
  )
  await page.route('**/api/v1/library/tracks**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) }),
  )
  await page.route('**/api/v1/playlists', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) }),
  )

  // Expose state to the WS trigger via a module-level ref (mirrors completeness).
  playlistSyncStateRef = state
}

// Module-level ref so the playlist-sync WS trigger can reflect the completion into
// the isolated playlist-sync state (separate from completenessStateRef/downloadState).
let playlistSyncStateRef: FullPlaylistSyncState | null = null

// installPlaylistSyncWsMock mirrors installWsMock but fires completion for the
// synced-playlist missing track (job-sp-miss-1 / ext-sp-miss-1 →
// syncMissingLibraryTrackId), reflects it into the playlist-sync download state,
// AND flips missingOwned so a re-fetched detail also shows the track owned.
export async function installPlaylistSyncWsMock(page: Page): Promise<WsTrigger> {
  let capturedWs: WebSocketRoute | null = null

  await page.routeWebSocket('**/api/v1/ws', (ws: WebSocketRoute) => {
    capturedWs = ws
  })

  return {
    complete: () =>
      new Promise<void>((resolve, reject) => {
        const deadline = Date.now() + 5000
        const poll = () => {
          if (capturedWs) {
            if (playlistSyncStateRef) {
              playlistSyncStateRef.downloads = [syncMissingCompletedJob()]
              playlistSyncStateRef.missingOwned = true
            }
            const frame = {
              type: 'download.complete',
              payload: {
                jobId: 'job-sp-miss-1',
                dedupKey: 'ext:spotify:ext-sp-miss-1',
                status: 'completed',
                progress: 100,
                source: 'spotify',
                externalId: 'ext-sp-miss-1',
                libraryTrackId: syncMissingLibraryTrackId,
              },
            }
            capturedWs.send(JSON.stringify(frame))
            resolve()
          } else if (Date.now() > deadline) {
            reject(new Error('installPlaylistSyncWsMock: WebSocket never opened within 5 s'))
          } else {
            setTimeout(poll, 20)
          }
        }
        poll()
      }),
  }
}

// WsTrigger lets the spec fire the completion frame at the right moment.
export type WsTrigger = { complete: () => Promise<void> }

// ─────────────────────────────────────────────────────────────────────────────
// Downloaders Settings mocks (Task 8): stateful adapters list with spotDL
// (track+album) and Lidarr (album only), so the two-column Settings section
// renders and reorder PUTs are observable.
//
// installDownloadersMocks is registered AFTER installApiMocks so its
// `**/api/v1/adapters` and `**/api/v1/adapters/**` handlers win (Playwright
// most-recently-registered-first). It returns a getter so the spec can
// inspect the current adapter state after PUTs.
// ─────────────────────────────────────────────────────────────────────────────

export type DownloaderAdapterInstance = {
  id: string
  type: string
  name: string
  enabled: boolean
  priority: number
  config: { granularities: Record<string, number> }
  capabilities: string[]
  supportedGranularities: string[]
  granularities: Record<string, number>
}

export type DownloadersMocksControl = {
  getAdapters: () => DownloaderAdapterInstance[]
  getLastPutBody: (id: string) => Record<string, unknown> | null
}

// Default adapter seed (spotDL supports track+album; Lidarr supports album only).
const defaultAdapterSeed: DownloaderAdapterInstance[] = [
  {
    id: 'spotdl-1',
    type: 'downloader',
    name: 'spotdl',
    enabled: true,
    priority: 0,
    config: { granularities: { track: 0, album: 0 } },
    capabilities: [],
    supportedGranularities: ['track', 'album'],
    granularities: { track: 0, album: 0 },
  },
  {
    id: 'lidarr-1',
    type: 'downloader',
    name: 'lidarr',
    enabled: true,
    priority: 1,
    config: { granularities: { album: 1 } },
    capabilities: [],
    supportedGranularities: ['album'],
    granularities: { album: 1 },
  },
]

// installDownloadersMocksWithSeed lets tests supply a custom initial adapter list.
// Useful for seeding specific granularities states (e.g. spotDL with album disabled).
export async function installDownloadersMocksWithSeed(
  page: Page,
  seed: DownloaderAdapterInstance[],
): Promise<DownloadersMocksControl> {
  return _installDownloadersMocksImpl(page, seed)
}

export async function installDownloadersMocks(page: Page): Promise<DownloadersMocksControl> {
  return _installDownloadersMocksImpl(page, defaultAdapterSeed)
}

async function _installDownloadersMocksImpl(
  page: Page,
  initialAdapters: DownloaderAdapterInstance[],
): Promise<DownloadersMocksControl> {
  // Mutable state: per-adapter granularities maps, updated by PUT /adapters/:id.
  const state: {
    adapters: DownloaderAdapterInstance[]
    lastPutBodies: Record<string, Record<string, unknown> | null>
  } = {
    // Deep-clone so each test has isolated mutable state.
    adapters: initialAdapters.map((a) => ({
      ...a,
      config: { ...a.config, granularities: { ...a.config.granularities } },
      granularities: { ...a.granularities },
    })),
    lastPutBodies: {},
  }

  // Helper: sync the top-level `granularities` field from `config.granularities`
  // so the Settings component (which reads `a.granularities`) stays in sync with
  // what updateAdapter PUT into `config.granularities`.
  function syncGranularities(adapter: DownloaderAdapterInstance): void {
    adapter.granularities = { ...adapter.config.granularities }
  }

  // GET /api/v1/adapters — list; PUT /api/v1/adapters/:id — update one instance.
  // Registered with a broad glob so it catches both the list and per-id routes.
  await page.route('**/api/v1/adapters', async (route: Route) => {
    if (route.request().method() === 'GET') {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(state.adapters),
      })
    }
    return route.continue()
  })

  // Per-id PUT: extract :id from the URL, update state.
  await page.route('**/api/v1/adapters/**', async (route: Route) => {
    if (route.request().method() !== 'PUT') return route.continue()

    const url = route.request().url()
    const id = decodeURIComponent(url.split('/api/v1/adapters/')[1] ?? '')
    const adapter = state.adapters.find((a) => a.id === id)
    if (!adapter) {
      return route.fulfill({ status: 404, contentType: 'application/json', body: JSON.stringify({ error: 'not found' }) })
    }

    let body: Record<string, unknown> = {}
    try {
      body = JSON.parse(route.request().postData() ?? '{}') as Record<string, unknown>
    } catch {
      // ignore parse errors
    }
    state.lastPutBodies[id] = body

    // Merge the config.granularities from the PUT body into the adapter state.
    const newConfig = (body.config ?? {}) as Record<string, unknown>
    const newGranularities = (newConfig.granularities ?? {}) as Record<string, number>
    adapter.config = { ...adapter.config, granularities: { ...adapter.config.granularities, ...newGranularities } }
    syncGranularities(adapter)

    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ data: adapter, pendingRestart: false }),
    })
  })

  return {
    getAdapters: () => state.adapters,
    getLastPutBody: (id: string) => state.lastPutBodies[id] ?? null,
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Request flow mocks (Task 11): request-only user submits a request → Pending;
// manager sees the Approval tab + Approve button. A mocked `request.updated` WS
// frame flips the row to "Added" and fires a toast.
//
// FULLY ISOLATED state: private closure `state`. Does NOT touch the core-loop
// `downloadState` nor any other spec's state. installRequestMocks is registered
// AFTER installApiMocks so its `**/api/v1/requests*` handler wins for this spec
// (Playwright matches most-recently-registered-first).
// ─────────────────────────────────────────────────────────────────────────────

// The canonical pending request that POST /requests returns.
export function pendingRequest() {
  return {
    id: 'req-1',
    requestedBy: 'user-requester',
    source: externalTrack.source,
    externalId: externalTrack.externalId,
    title: externalTrack.title,
    artist: externalTrack.artist,
    album: externalTrack.album,
    isrc: externalTrack.isrc,
    durationMs: externalTrack.durationMs,
    status: 'pending' as const,
    createdAt: 1700000001,
  }
}

// The fulfilled version of the same request (for the WS frame).
export function fulfilledRequest() {
  return { ...pendingRequest(), status: 'fulfilled' as const }
}

// ── Album-request fixtures ────────────────────────────────────────────────────
// A pending album request (kind:"album") for the mocked album al-1.
export const mockAlbumId = 'al-1'
export const mockAlbumName = 'Mock Album'
export const mockAlbumArtist = 'Mock Artist'

export function pendingAlbumRequest() {
  return {
    id: 'req-album-1',
    requestedBy: 'user-requester',
    kind: 'album' as const,
    source: 'spotify',
    externalId: mockAlbumId,
    title: mockAlbumName,
    artist: mockAlbumArtist,
    album: mockAlbumName,
    status: 'pending' as const,
    createdAt: 1700000002,
  }
}

export function fulfilledAlbumRequest() {
  return { ...pendingAlbumRequest(), status: 'fulfilled' as const }
}

// installAlbumDetailMock registers the album detail route (GET /api/v1/album/spotify/al-1)
// returning the partial album (1 owned, 1 missing) so the Album page renders.
// The per-track DownloadAction routes /api/v1/downloads and /api/v1/adapters are
// already handled by installApiMocks.
export async function installAlbumDetailMock(page: Page): Promise<void> {
  await page.route('**/api/v1/album/spotify/al-1', (route: Route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(albumDetailPartial()),
    }),
  )
}

// installAlbumRequestMocks is the isolated request-state handler for the album
// request e2e tests. It mirrors installRequestMocks but the POST /requests handler
// captures the request body so the spec can assert `kind === "album"`.
type AlbumRequestState = {
  requests: ReturnType<typeof pendingAlbumRequest>[]
  lastPostBody: Record<string, unknown> | null
}

let albumRequestStateRef: AlbumRequestState | null = null

export async function installAlbumRequestMocks(
  page: Page,
): Promise<{ getLastPostBody: () => Record<string, unknown> | null }> {
  const state: AlbumRequestState = { requests: [], lastPostBody: null }
  albumRequestStateRef = state

  await page.route('**/api/v1/requests/mine', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(state.requests) }),
  )

  await page.route('**/api/v1/requests', async (route: Route) => {
    if (route.request().method() === 'POST') {
      const bodyText = route.request().postData() ?? '{}'
      try {
        state.lastPostBody = JSON.parse(bodyText) as Record<string, unknown>
      } catch {
        state.lastPostBody = null
      }
      const req = pendingAlbumRequest()
      state.requests = [req]
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(req) })
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(state.requests.filter((r) => r.status === 'pending')),
    })
  })

  await page.route('**/api/v1/requests/*/approve', (route: Route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ ...pendingAlbumRequest(), status: 'approved' }),
    }),
  )

  return { getLastPostBody: () => state.lastPostBody }
}

// installAlbumRequestWsMock — sends a `request.updated` (status → fulfilled)
// for the album request. Mirrors installRequestWsMock.
export async function installAlbumRequestWsMock(page: Page): Promise<RequestWsTrigger> {
  let capturedWs: WebSocketRoute | null = null

  await page.routeWebSocket('**/api/v1/ws', (ws: WebSocketRoute) => {
    capturedWs = ws
  })

  return {
    fulfill: () =>
      new Promise<void>((resolve, reject) => {
        const deadline = Date.now() + 5000
        const poll = () => {
          if (capturedWs) {
            if (albumRequestStateRef) {
              albumRequestStateRef.requests = [fulfilledAlbumRequest()]
            }
            const frame = {
              type: 'request.updated',
              payload: {
                request: fulfilledAlbumRequest(),
                targetUserId: 'user-requester',
                forManagers: false,
              },
            }
            capturedWs.send(JSON.stringify(frame))
            resolve()
          } else if (Date.now() > deadline) {
            reject(new Error('installAlbumRequestWsMock: WebSocket never opened within 5 s'))
          } else {
            setTimeout(poll, 20)
          }
        }
        poll()
      }),
  }
}

type RequestState = { requests: ReturnType<typeof pendingRequest>[] }

// Module-level ref so the WS trigger can access the mutable request state.
let requestStateRef: RequestState | null = null

export async function installRequestMocks(page: Page): Promise<void> {
  const state: RequestState = { requests: [] }
  requestStateRef = state

  // POST /requests → enqueue a pending request; GET /requests/mine → the list.
  await page.route('**/api/v1/requests/mine', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(state.requests) }),
  )

  await page.route('**/api/v1/requests', (route: Route) => {
    if (route.request().method() === 'POST') {
      const req = pendingRequest()
      state.requests = [req]
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(req) })
    }
    // GET /requests?status=pending → the approval queue.
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(state.requests.filter((r) => r.status === 'pending')),
    })
  })

  // POST /requests/{id}/approve → approved version.
  await page.route('**/api/v1/requests/*/approve', (route: Route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ ...pendingRequest(), status: 'approved' }),
    }),
  )
}

// RequestWsTrigger lets the spec fire the request.updated WS frame.
export type RequestWsTrigger = { fulfill: () => Promise<void> }

// installRequestWsMock intercepts the WS and returns a trigger that sends a
// `request.updated` frame (status → fulfilled). Mirrors the shape of installWsMock.
export async function installRequestWsMock(page: Page): Promise<RequestWsTrigger> {
  let capturedWs: WebSocketRoute | null = null

  await page.routeWebSocket('**/api/v1/ws', (ws: WebSocketRoute) => {
    capturedWs = ws
  })

  return {
    fulfill: () =>
      new Promise<void>((resolve, reject) => {
        const deadline = Date.now() + 5000
        const poll = () => {
          if (capturedWs) {
            // Reflect the fulfillment in the request state so any subsequent
            // GET /requests/mine returns the fulfilled request.
            if (requestStateRef) {
              requestStateRef.requests = [fulfilledRequest()]
            }
            const frame = {
              type: 'request.updated',
              payload: {
                request: fulfilledRequest(),
                targetUserId: 'user-requester',
                forManagers: false,
              },
            }
            capturedWs.send(JSON.stringify(frame))
            resolve()
          } else if (Date.now() > deadline) {
            reject(new Error('installRequestWsMock: WebSocket never opened within 5 s'))
          } else {
            setTimeout(poll, 20)
          }
        }
        poll()
      }),
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Artist "Request all" flow mocks (Task 3): artist with 2 albums — one partial
// (ownedCount < totalCount) and one fully owned — so "Request all" only batches
// the partial album. POST /requests/batch is captured for body assertions.
//
// FULLY ISOLATED state: private closure. Does NOT touch the core-loop
// `downloadState` or any other spec's state. installArtistRequestAllMocks is
// registered AFTER installApiMocks so its handlers win (most-recently-registered-first).
// ─────────────────────────────────────────────────────────────────────────────

export const requestAllArtistId = 'art-reqall-1'
export const requestAllPartialAlbumId = 'al-partial-1'
export const requestAllFullAlbumId = 'al-full-1'
export const requestAllArtistName = 'Request Artist'
export const requestAllPartialAlbumName = 'Partial Album'
export const requestAllFullAlbumName = 'Full Album'

// The artist detail with 2 albums in the discography.
function requestAllArtistDetail() {
  return {
    source: 'spotify',
    id: requestAllArtistId,
    name: requestAllArtistName,
    resolved: true,
    albums: [
      {
        source: 'spotify',
        externalId: requestAllPartialAlbumId,
        name: requestAllPartialAlbumName,
        year: 2021,
        kind: 'album',
        totalTracks: 3,
        coverUrl: '',
      },
      {
        source: 'spotify',
        externalId: requestAllFullAlbumId,
        name: requestAllFullAlbumName,
        year: 2019,
        kind: 'album',
        totalTracks: 2,
        coverUrl: '',
      },
    ],
  }
}

// Coverage SSE frames for the artist:
//   - al-partial-1: partial (1 owned of 3)
//   - al-full-1:    full  (2 owned of 2)
function requestAllCoverageFrames() {
  return [
    {
      source: 'spotify',
      externalAlbumId: requestAllPartialAlbumId,
      state: 'partial',
      ownedCount: 1,
      totalCount: 3,
      libraryAlbumId: '',
      missingTracks: [
        { source: 'spotify', externalId: 'ext-ra-miss-1', title: 'Missing 1', durationMs: 180_000 },
        { source: 'spotify', externalId: 'ext-ra-miss-2', title: 'Missing 2', durationMs: 160_000 },
      ],
    },
    {
      source: 'spotify',
      externalAlbumId: requestAllFullAlbumId,
      state: 'full',
      ownedCount: 2,
      totalCount: 2,
      libraryAlbumId: 'lib-al-full-1',
      missingTracks: [],
    },
  ]
}

type ArtistRequestAllState = {
  lastBatchBody: { items?: unknown[] } | null
  batchRequests: unknown[]
}

let artistRequestAllStateRef: ArtistRequestAllState | null = null

export async function installArtistRequestAllMocks(
  page: Page,
): Promise<{ getLastBatchBody: () => { items?: unknown[] } | null }> {
  const state: ArtistRequestAllState = { lastBatchBody: null, batchRequests: [] }
  artistRequestAllStateRef = state

  // Artist detail
  await page.route(
    `**/api/v1/artist/spotify/${requestAllArtistId}`,
    (route: Route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(requestAllArtistDetail()),
      }),
  )

  // Coverage SSE — served-once-then-204 (mirrors everywhere-search + completeness mocks)
  let coverageServed = false
  await page.route(
    `**/api/v1/artist/spotify/${requestAllArtistId}/coverage`,
    (route: Route) => {
      if (coverageServed) return route.fulfill({ status: 204, body: '' })
      coverageServed = true
      // Multi-frame SSE: two data lines, one per album.
      const frames = requestAllCoverageFrames()
      const body = frames.map((f) => `data: ${JSON.stringify(f)}\n\n`).join('')
      return route.fulfill({ status: 200, contentType: 'text/event-stream', body })
    },
  )

  // POST /requests/batch — capture body, respond with BatchRequestResult
  await page.route('**/api/v1/requests/batch', async (route: Route) => {
    if (route.request().method() === 'POST') {
      const raw = route.request().postData() ?? '{}'
      try {
        state.lastBatchBody = JSON.parse(raw) as { items?: unknown[] }
      } catch {
        state.lastBatchBody = null
      }
      const items = (state.lastBatchBody?.items ?? []) as Array<{ externalId: string; title: string; artist: string; kind: string }>
      const requests = items.map((item, i) => ({
        id: `req-batch-${i + 1}`,
        requestedBy: 'user-owner',
        kind: item.kind,
        source: 'spotify',
        externalId: item.externalId,
        title: item.title,
        artist: item.artist,
        status: 'pending' as const,
        createdAt: Date.now() / 1000,
      }))
      state.batchRequests = requests
      const result = { created: requests.length, skipped: 0, requests }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(result),
      })
    }
    return route.continue()
  })

  return { getLastBatchBody: () => state.lastBatchBody }
}

// ─────────────────────────────────────────────────────────────────────────────
// Request-quota cap mock (Task 3 — Case B):
// Same artist + coverage as installArtistRequestAllMocks, but POST /requests/batch
// responds with quotaCapped: 2 (created: 1, skipped: 0) so the toast should say
// "2 not requested (limit reached)".
// ─────────────────────────────────────────────────────────────────────────────
export async function installRequestQuotaCapMocks(page: Page): Promise<void> {
  // Artist detail — same artist as installArtistRequestAllMocks.
  await page.route(
    `**/api/v1/artist/spotify/${requestAllArtistId}`,
    (route: Route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(requestAllArtistDetail()),
      }),
  )

  // Coverage SSE — served-once-then-204.
  let coverageServed = false
  await page.route(
    `**/api/v1/artist/spotify/${requestAllArtistId}/coverage`,
    (route: Route) => {
      if (coverageServed) return route.fulfill({ status: 204, body: '' })
      coverageServed = true
      const frames = requestAllCoverageFrames()
      const body = frames.map((f) => `data: ${JSON.stringify(f)}\n\n`).join('')
      return route.fulfill({ status: 200, contentType: 'text/event-stream', body })
    },
  )

  // POST /requests/batch — quota capped: 1 created, 2 capped.
  await page.route('**/api/v1/requests/batch', async (route: Route) => {
    if (route.request().method() === 'POST') {
      const result = {
        created: 1,
        skipped: 0,
        quotaCapped: 2,
        requests: [
          {
            id: 'req-quota-cap-1',
            requestedBy: 'user-owner',
            kind: 'album',
            source: 'spotify',
            externalId: requestAllPartialAlbumId,
            title: requestAllPartialAlbumName,
            artist: requestAllArtistName,
            status: 'pending' as const,
            createdAt: Date.now() / 1000,
          },
        ],
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(result),
      })
    }
    return route.continue()
  })
}

// installWsMock intercepts the realtime WebSocket. On connect it does NOT send any
// frame; instead it captures the WebSocketRoute and returns a WsTrigger. The spec
// calls await ws.complete() ONLY AFTER clicking the Download button (which fires
// POST /downloads and upserts the queued job-1). complete() sends the
// download.complete frame so applyEvent flips job-1 to completed+libraryTrackId
// and the row becomes in-library. page.routeWebSocket is async — always await it.
export async function installWsMock(page: Page): Promise<WsTrigger> {
  let capturedWs: WebSocketRoute | null = null

  await page.routeWebSocket('**/api/v1/ws', (ws: WebSocketRoute) => {
    // Fully mocked — do not connectToServer(). Capture for later use.
    capturedWs = ws
  })

  return {
    complete: () =>
      new Promise<void>((resolve, reject) => {
        const deadline = Date.now() + 5000
        const poll = () => {
          if (capturedWs) {
            // Reflect the completion in the resync source too, so any in-flight or
            // later GET /downloads returns the completed job rather than wiping it.
            downloadState.jobs = [completedJob()]
            const frame = {
              type: 'download.complete',
              payload: {
                jobId: 'job-1',
                dedupKey: `isrc:${externalTrack.isrc.toLowerCase()}`,
                status: 'completed',
                progress: 100,
                source: externalTrack.source,
                externalId: externalTrack.externalId,
                libraryTrackId,
              },
            }
            capturedWs.send(JSON.stringify(frame))
            resolve()
          } else if (Date.now() > deadline) {
            reject(new Error('installWsMock: WebSocket never opened within 5 s'))
          } else {
            setTimeout(poll, 20)
          }
        }
        poll()
      }),
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// A library of any size, served in pages like the real server (X-Total-Count,
// offset/limit, filter by q), and a WebSocket that sends whatever a spec asks.
// ─────────────────────────────────────────────────────────────────────────────

const num = (i: number) => String(i + 1).padStart(3, '0')

/** Library song number i (from 0): "Song 001" on "Album 001" and so on. */
export function librarySong(i: number) {
  return {
    id: `song-${i}`,
    title: `Song ${num(i)}`,
    artist: 'Mock Artist',
    artistId: 'art-1',
    album: `Album ${num(i)}`,
    albumId: `album-${i}`,
    coverArtId: '',
    trackNumber: 1,
    discNumber: 1,
    durationMs: 200_000,
    bitRate: 320,
    suffix: 'mp3',
    contentType: 'audio/mpeg',
  }
}

function libraryAlbum(i: number) {
  return { id: `album-${i}`, name: `Album ${num(i)}`, artist: 'Mock Artist', artistId: 'art-1', year: 2000, songCount: 1, coverArtId: '' }
}

/** Serves the songs and albums; returns the URLs asked for, in order. */
export async function installLibraryMocks(page: Page, size: { songs?: number; albums?: number }): Promise<string[]> {
  const asked: string[] = []
  const serve = (rows: { title?: string; name?: string }[]) => (route: Route) => {
    const url = new URL(route.request().url())
    asked.push(url.pathname + url.search)
    const q = (url.searchParams.get('q') ?? '').toLowerCase()
    const found = rows.filter((r) => (r.title ?? r.name ?? '').toLowerCase().includes(q))
    if (url.searchParams.get('order') === 'desc') found.reverse()
    const offset = Number(url.searchParams.get('offset') ?? 0)
    const limit = Number(url.searchParams.get('limit') ?? 50)
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      headers: { 'X-Total-Count': String(found.length), 'X-Library-Source': 'index' },
      body: JSON.stringify(found.slice(offset, offset + limit)),
    })
  }
  await page.route('**/api/v1/library/tracks?**', serve(Array.from({ length: size.songs ?? 0 }, (_, i) => librarySong(i))))
  await page.route('**/api/v1/library/albums?**', serve(Array.from({ length: size.albums ?? 0 }, (_, i) => libraryAlbum(i))))
  await page.route('**/api/v1/library/artists**', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }),
  )
  await page.route('**/api/v1/playlists', (route: Route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }),
  )
  return asked
}

/** Returns a function that sends a frame, once the page has connected. */
export async function installFrameWsMock(page: Page): Promise<(type: string, payload: unknown) => Promise<void>> {
  let open: (ws: WebSocketRoute) => void
  const connected = new Promise<WebSocketRoute>((resolve) => { open = resolve })
  await page.routeWebSocket('**/api/v1/ws', (ws: WebSocketRoute) => open(ws))
  return async (type, payload) => (await connected).send(JSON.stringify({ type, payload }))
}

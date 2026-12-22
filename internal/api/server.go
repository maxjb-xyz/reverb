package api

import (
	"context"
	"github.com/maxjb-xyz/reverb/internal/analysis"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/discord"
	"github.com/maxjb-xyz/reverb/internal/discover"
	"github.com/maxjb-xyz/reverb/internal/dj"
	"github.com/maxjb-xyz/reverb/internal/engine"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/follow"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/likes"
	"github.com/maxjb-xyz/reverb/internal/mixes"
	"github.com/maxjb-xyz/reverb/internal/notification"
	"github.com/maxjb-xyz/reverb/internal/play"
	"github.com/maxjb-xyz/reverb/internal/playback"
	"github.com/maxjb-xyz/reverb/internal/playlistshare"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/request"
	"github.com/maxjb-xyz/reverb/internal/resolver"
	"github.com/maxjb-xyz/reverb/internal/scrobble"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store/db"
	"github.com/maxjb-xyz/reverb/internal/taste"
	"github.com/maxjb-xyz/reverb/internal/transcode"
)

// Streamer is the subset of *search.Aggregator the SSE handler needs.
// *search.Aggregator satisfies it.
type Streamer interface {
	Stream(ctx context.Context, q string, t core.EntityType) <-chan search.Envelope
}

// EventSubscriber is the EventBus slice the API needs: the WebSocket listens, and
// playlist handlers announce changes.
type EventSubscriber interface {
	Subscribe(topic string) (<-chan events.Event, func())
	Publish(ev events.Event)
}

// DownloadManager is the subset of *download.Manager the API needs. Stop is used
// by the live-reload path to shut down the previous Manager after a new one has
// been swapped in.
type DownloadManager interface {
	Enqueue(ctx context.Context, req core.DownloadRequest) (core.DownloadJob, error)
	List(ctx context.Context) ([]core.DownloadJob, error)
	Cancel(ctx context.Context, jobID string) error
	Retry(ctx context.Context, jobID string, manualURL string) (core.DownloadJob, error)
	Pause()
	Resume()
	IsPaused() bool
	Clear(ctx context.Context, jobID string) error
	ClearFinished(ctx context.Context) ([]string, error)
	Stop()
}

// PlaylistOwnerStore is the persistence slice the playlist access checks need.
// *db.Queries (from store.Store.Q()) satisfies it directly. Who may do what is
// decided ONLY in the API handlers: playlistsync.Service, which the background
// scheduler also drives, doesn't check. When nil, only admins get in.
type PlaylistOwnerStore = playlistshare.Store

// AdapterStore is the persistence slice the adapter + settings handlers need.
// *db.Queries (from store.Store.Q()) satisfies it directly.
type AdapterStore interface {
	ListAdapterInstances(ctx context.Context) ([]db.AdapterInstance, error)
	GetAdapterInstance(ctx context.Context, id string) (db.AdapterInstance, error)
	CreateAdapterInstance(ctx context.Context, arg db.CreateAdapterInstanceParams) error
	UpdateAdapterInstance(ctx context.Context, arg db.UpdateAdapterInstanceParams) error
	DeleteAdapterInstance(ctx context.Context, id string) error
	GetSetting(ctx context.Context, key string) (string, error)
	UpsertSetting(ctx context.Context, arg db.UpsertSettingParams) error
}

// ConfigDirty tracks whether settings config changed since startup. Adapter
// mutations now apply live (no restart), so this is retained only for any
// non-adapter settings flow; the adapter handlers never set it.
type ConfigDirty interface {
	Set()
	Dirty() bool
}

// ServiceReloader rebuilds the active library/search/download/coverage/sync services
// from the current DB state and returns them. The returned Manager (if any) is
// already Started; the server Stops the previous one after swapping the new one in.
// A nil interface result means "no service of that kind is configured".
type ServiceReloader interface {
	Reload(ctx context.Context) (lib library.LibraryAdapter, search Streamer, coverage CoverageService, downloads DownloadManager, sync SyncService, err error)
}

// Resolver is the subset of *resolver.Service consumed by the cover/stream
// handlers. Declared as an interface so tests can inject a recording fake without
// requiring a real DB-backed resolver.
type Resolver interface {
	Resolve(ctx context.Context, catalogID string) (resolver.Addressing, error)
}

type Deps struct {
	Auth             *auth.Service
	Library          library.LibraryAdapter
	SearchAggregator Streamer
	Coverage         CoverageService
	Search           *registry.Registry
	Downloader       *registry.Registry
	Lib              *registry.Registry
	Downloads        DownloadManager
	Sync             SyncService
	Events           EventSubscriber
	Adapters         AdapterStore
	// PlaylistOwner backs the playlist access checks in the API handlers. When
	// nil, playlists are closed to everyone.
	PlaylistOwner PlaylistOwnerStore
	ConfigDirty   ConfigDirty
	Reload        ServiceReloader
	Dev           bool
	Version       string
	// DataDir is the directory where Reverb persists app data (same dir as the
	// SQLite DB). Used by the playlist-cover upload handler. When empty, cover
	// uploads are unavailable.
	DataDir string
	// LibraryStatus reports (mode, state) for the bundled-library status endpoint.
	// nil in tests/legacy — handler falls back based on whether a library adapter is present.
	LibraryStatus func() (mode string, state string)
	// Requests is the request service. Nil in tests/legacy that don't use the request system.
	Requests *request.Service
	// Notifications is the notification service. Nil in tests/legacy that don't use notifications.
	Notifications *notification.Service
	// Resolver maps catalog IDs to current backend addressing. It is a long-lived
	// singleton constructed once in the composition root with a provider that reads
	// the LIVE matcher, so it survives adapter hot-reloads (the matcher is rebuilt
	// on each reload). Nil in tests/legacy that don't use the addressing boundary.
	Resolver Resolver
	// Play records user play events and mints catalog IDs. Nil in tests/legacy
	// that don't exercise the listening-history boundary.
	Play *play.Service
	// Stats provides per-user listening statistics. Nil in tests/legacy that
	// don't exercise the stats boundary.
	Stats *play.Stats
	// Scrobble submits plays to external scrobbling providers (e.g. Last.fm).
	// Nil in tests/legacy that don't exercise the scrobbling boundary.
	Scrobble *scrobble.Service
	// Lyrics resolves track lyrics (local tags → LRCLIB, DB-cached). Nil in
	// tests/legacy wiring — the lyrics endpoint serves 204.
	Lyrics LyricsProvider
	// VoiceReg holds the DJ voice adapters, shown with the other providers.
	VoiceReg *registry.Registry
	// Voice is the DJ's voice. Nil disables the /dj/say endpoint.
	Voice VoiceService
	// LLMReg holds the DJ writer models, shown with the other providers.
	LLMReg *registry.Registry
	// AnalyzerReg holds the optional audio analyzers, shown with the other providers.
	AnalyzerReg *registry.Registry
	// Analysis runs the optional audio analysis (nil in tests that don't need it).
	Analysis *analysis.Service
	// LLM writes DJ lines. Nil means templates only.
	LLM LLMService
	// DJCatalog lists the library's artists and genres for reading DJ
	// requests. Nil reads requests with lanes and periods only.
	DJCatalog dj.Catalog
	// Taste records listen outcomes, playlist/download signals and thumbs-down,
	// and serves per-user taste profiles. Nil in tests/legacy wiring — listen
	// and feedback endpoints answer 503 and signal hooks are skipped.
	Taste *taste.Service
	// Likes stores what each user liked. Nil in tests/legacy wiring — its
	// endpoints answer 503.
	Likes *likes.Service
	// LibIndex is the recommendation engine's library index and artist-
	// similarity map. Nil in tests/legacy wiring — its endpoints answer 503.
	LibIndex *libindex.Service
	// Engine picks songs for radio, the DJ's lanes and mixes. Nil in
	// tests/legacy wiring — its endpoints answer 503.
	Engine *engine.Engine
	// Mixes serves daily and custom mixes. Nil in tests/legacy wiring — its
	// endpoints answer 503.
	Mixes *mixes.Service
	// Discover serves Discover Weekly. Nil in tests/legacy wiring — its
	// endpoints answer 503.
	Discover *discover.Service

	// Follow serves followed artists and their new releases. Nil in tests and
	// legacy wiring: its routes answer 503.
	Follow *follow.Service
	// Playback holds each account's listening session and its devices (the
	// Spotify Connect-style device picker). Nil turns the WebSocket's
	// playback frames off.
	Playback *playback.Hub
	// Discord runs the optional Discord bot; DiscordLinks ties Discord
	// accounts to Reverb accounts. Nil turns the endpoints off.
	Discord      DiscordBot
	DiscordLinks *discord.Links
	// Transcode makes and caches lower-quality copies for /stream. Nil sends
	// the original at every quality.
	Transcode *transcode.Service
}

type Server struct {
	deps   Deps
	router chi.Router

	// authLimiter throttles the login/signup/setup endpoints per client IP to
	// slow online password guessing.
	authLimiter *rateLimiter
	// djSayLimiter throttles voice-line rendering per user.
	djSayLimiter *rateLimiter
	// djLineLimiter throttles DJ line writing per user.
	djLineLimiter *rateLimiter
	// signer makes and checks signed media links.
	signer *mediaSigner
	// shares decides who may do what with a playlist. Nil without a store.
	shares *playlistshare.Service
	// wsRecheckEvery is how often an open WebSocket's session is checked.
	wsRecheckEvery time.Duration

	// live holds the currently active services. Handlers read them through the
	// getters under the RLock; reload swaps them under the write lock so adapter
	// mutations take effect without a restart.
	mu   sync.RWMutex
	live struct {
		library   library.LibraryAdapter
		search    Streamer
		coverage  CoverageService
		downloads DownloadManager
		// sync is reload-swapped alongside coverage: when the Spotify adapter or
		// library changes, the new SyncService (or nil) is atomically installed
		// without a restart.
		sync SyncService
	}
}

func NewServer(deps Deps) *Server {
	s := &Server{deps: deps, router: chi.NewRouter()}
	// Auth endpoints: at most 10 attempts per IP per minute. Generous enough that
	// a human never notices, tight enough that bcrypt-slowed guessing stays slow.
	s.authLimiter = newRateLimiter(10, time.Minute, nil)
	s.djSayLimiter = newRateLimiter(djSayPerMinute, time.Minute, nil)
	s.djLineLimiter = newRateLimiter(djLinePerMinute, time.Minute, nil)
	s.wsRecheckEvery = wsRecheckEvery
	if deps.PlaylistOwner != nil {
		s.shares = playlistshare.New(deps.PlaylistOwner, deps.Events)
	}
	s.signer = &mediaSigner{store: deps.Adapters, now: time.Now}
	s.live.library = deps.Library
	s.live.search = deps.SearchAggregator
	s.live.coverage = deps.Coverage
	s.live.downloads = deps.Downloads
	s.live.sync = deps.Sync
	// Ensure the playlist-covers directory exists when a data dir is configured.
	if deps.DataDir != "" {
		_ = os.MkdirAll(filepath.Join(deps.DataDir, "playlist-covers"), 0o755)
	}
	s.routes()
	return s
}

// library / searchAggregator / downloads return the currently active service
// under the read lock. Any may be nil when nothing of that kind is configured.
func (s *Server) library() library.LibraryAdapter {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.live.library
}

func (s *Server) searchAggregator() Streamer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.live.search
}

func (s *Server) downloads() DownloadManager {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.live.downloads
}

// reload rebuilds the active services from the current DB state and atomically
// swaps them in. The previous download Manager is Stopped after the swap so
// in-flight reads never see a stopped Manager. A no-op when no reloader is wired.
func (s *Server) reload(ctx context.Context) error {
	if s.deps.Reload == nil {
		return nil
	}
	lib, srch, cov, dl, snc, err := s.deps.Reload.Reload(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	old := s.live.downloads
	s.live.library, s.live.search, s.live.coverage, s.live.downloads, s.live.sync = lib, srch, cov, dl, snc
	s.mu.Unlock()
	// Stop the previous Manager only after the new one is swapped in, and never
	// stop a nil or unchanged Manager.
	if old != nil && old != dl {
		old.Stop()
	}
	return nil
}

func (s *Server) Handler() http.Handler { return s.router }

func (s *Server) routes() {
	s.router.Use(middleware.Recoverer)
	s.router.Use(s.securityHeaders)
	s.router.Use(compress)

	s.router.Route("/api/v1", func(r chi.Router) {
		// Reject cross-origin state-changing requests (defense-in-depth over the
		// cookie's SameSite=Lax). Applies to every /api/v1 mutation, public or not.
		r.Use(s.csrfGuard)

		// public
		r.Get("/health", s.handleHealth)
		r.Get("/setup/status", s.handleSetupStatus)
		r.Post("/auth/logout", s.handleLogout)
		r.Get("/auth/registration-status", s.handleRegistrationStatus)
		r.Get("/openapi.yaml", s.handleOpenAPI)
		r.Get("/version", s.handleVersion)

		// public auth endpoints, rate-limited per IP to slow password guessing.
		r.Group(func(ar chi.Router) {
			ar.Use(s.rateLimitAuth)
			ar.Post("/setup/admin", s.handleSetupAdmin)
			ar.Post("/auth/login", s.handleLogin)
			ar.Post("/auth/signup", s.handleSignup)
		})

		// media: a session or a signed link. Nothing else may accept a link.
		r.Group(func(sr chi.Router) {
			sr.Use(s.requireAuthOrSignature)
			sr.Get("/stream/{id}", s.handleStream)
			sr.Head("/stream/{id}", s.handleStream)
			sr.Get("/cover/{id}", s.handleCover)
			sr.Head("/cover/{id}", s.handleCover)
		})

		// protected
		r.Group(func(pr chi.Router) {
			pr.Use(s.requireAuth)
			pr.Get("/account", s.handleAccount)
			pr.Patch("/account/profile", s.handleChangeUsername)
			pr.Post("/account/password", s.handleChangePassword)
			pr.Post("/account/logout-all", s.handleLogoutAll)
			pr.Get("/account/sessions", s.handleListSessions)
			pr.Delete("/account/sessions/{id}", s.handleDeleteSession)
			pr.Get("/me", s.handleMe)
			pr.Get("/config/pending-restart", s.handlePendingRestart)
			pr.Get("/library/status", s.handleLibraryStatus)
			pr.Get("/library/search", s.handleLibrarySearch)
			pr.Get("/library/changes", s.handleLibraryChanges)
			pr.Get("/library/artists", s.handleLibraryArtists)
			pr.Get("/library/artist/{id}", s.handleLibraryArtist)
			pr.Get("/library/album/{id}", s.handleLibraryAlbum)
			pr.Get("/library/albums", s.handleLibraryAlbums)
			pr.Get("/library/tracks", s.handleLibraryTracks)
			pr.Get("/library/genres", s.handleLibraryGenres)
			pr.Get("/library/decades", s.handleLibraryDecades)
			pr.Get("/library/moods", s.handleLibraryMoods)
			pr.Get("/library/track/{id}/peaks", s.handleTrackPeaks)
			pr.Get("/library/track/{id}/lyrics", s.handleTrackLyrics)
			pr.Get("/collection", s.handleCollection)
			pr.Post("/media/sign", s.handleSignMedia)
			pr.Get("/search/everywhere", s.handleEverywhere)
			pr.Get("/artist/{source}/{id}", s.handleArtistDetail)
			pr.Get("/artist/{source}/{id}/profile", s.handleArtistProfile)
			pr.Get("/artist/{source}/{id}/coverage", s.handleArtistCoverage)
			pr.Get("/album/{source}/{id}", s.handleAlbumDetail)
			// playlist READS stay on plain auth (access is enforced in-handler), and
			// so does leaving one: it needs no capability to get out.
			pr.Get("/playlists", s.handleListSyncedPlaylists)
			pr.Get("/playlists/external/{source}/{id}", s.handleExternalPlaylistPreview)
			pr.Get("/playlists/{id}", s.handleSyncedPlaylistDetail)
			pr.Get("/playlists/{id}/cover", s.handleServePlaylistCover)
			pr.Post("/playlists/{id}/leave", s.handleLeavePlaylist)
			// download queue READS stay on plain auth; the mutating controls
			// (pause/resume/clear/cancel/retry) are gated below — the queue is a
			// single global resource, so any authenticated user must not be able to
			// pause it or cancel/clear another user's jobs.
			pr.Get("/downloads/queue", s.handleQueueState)
			pr.Get("/downloads", s.handleListDownloads)
			pr.Get("/ws", s.handleWS)
			pr.Get("/notifications", s.handleListNotifications)
			pr.Post("/notifications/read", s.handleMarkNotificationsRead)
			pr.Post("/plays", s.handlePlay)
			pr.Get("/settings/appearance", s.handleGetAppearance)
			pr.Post("/plays/batch", s.handlePlaysBatch)
			pr.Patch("/plays/{id}", s.handleUpdatePlay)
			pr.Delete("/plays/{id}", s.handleDeletePlay)
			// scrobbling
			pr.Post("/scrobble/lastfm/auth-url", s.handleScrobbleAuthURL)
			pr.Post("/scrobble/lastfm/complete", s.handleScrobbleComplete)
			pr.Delete("/scrobble/lastfm", s.handleScrobbleUnlink)
			pr.Get("/scrobble/links", s.handleScrobbleLinks)
			pr.Get("/discord/link", s.handleGetDiscordLink)
			pr.Post("/discord/link-code", s.handleCreateDiscordLinkCode)
			pr.Delete("/discord/link", s.handleDeleteDiscordLink)
			pr.Post("/scrobble/nowplaying", s.handleScrobbleNowPlaying)
			pr.Get("/stats/summary", s.handleStatsSummary)
			pr.Get("/stats/top/tracks", s.handleStatsTopTracks)
			pr.Get("/stats/top/artists", s.handleStatsTopArtists)
			pr.Get("/stats/top/albums", s.handleStatsTopAlbums)
			pr.Get("/stats/timeline", s.handleStatsTimeline)
			pr.Get("/stats/clock", s.handleStatsClock)
			pr.Get("/stats/recent", s.handleStatsRecent)
			pr.Get("/stats/entity", s.handleStatsEntity)
			pr.Post("/stats/play-counts", s.handlePlayCounts)
			pr.Get("/dj/voice", s.handleDJVoice)
			pr.Get("/dj/status", s.handleDJStatus)
			pr.Post("/dj/line", s.handleDJLine)
			pr.Post("/dj/request", s.handleDJRequest)
			pr.Post("/dj/say", s.handleDJSay)
			pr.Get("/dj/clips/{id}", s.handleDJClip)
			pr.Post("/listens", s.handleListen)
			pr.Post("/listens/batch", s.handleListensBatch)
			pr.Get("/taste/profile", s.handleTasteProfile)
			pr.Get("/taste/feedback", s.handleListTasteFeedback)
			pr.Put("/taste/feedback", s.handleSetTasteFeedback)
			pr.Delete("/taste/feedback/{kind}/{key}", s.handleClearTasteFeedback)
			pr.Get("/likes", s.handleListLikes)
			pr.Put("/likes", s.handleLike)
			pr.Post("/likes/lookup", s.handleLookupLikes)
			pr.Delete("/likes/{kind}/{key}", s.handleUnlike)
			pr.Get("/artists/similar", s.handleSimilarArtists)
			pr.Post("/engine/next", s.handleEngineNext)
			pr.Get("/engine/stations", s.handleEngineStations)
			pr.Get("/engine/genres", s.handleEngineGenres)
			pr.Get("/mixes", s.handleListMixes)
			pr.Post("/mixes", s.handleCreateMix)
			pr.Get("/mixes/{id}", s.handleGetMix)
			pr.Put("/mixes/{id}", s.handleUpdateMix)
			pr.Delete("/mixes/{id}", s.handleDeleteMix)
			pr.Post("/mixes/{id}/refresh", s.handleRefreshMix)
			pr.Post("/mixes/daily/rebuild", s.handleRebuildDailyMixes)
			pr.Get("/discover", s.handleDiscover)
			pr.Post("/discover/regenerate", s.handleRegenerateDiscover)
			pr.Get("/discover/prefs", s.handleGetDiscoverPrefs)
			pr.Put("/discover/prefs", s.handlePutDiscoverPrefs)
			pr.Get("/following", s.handleListFollowing)
			pr.Post("/following", s.handleFollow)
			pr.Delete("/following/{id}", s.handleUnfollow)
			pr.Get("/following/status", s.handleFollowStatus)
			pr.Get("/following/releases", s.handleFollowReleases)
			pr.Get("/following/prefs", s.handleGetFollowPrefs)
			pr.Put("/following/prefs", s.handlePutFollowPrefs)

			// manage library & integrations: adapter CRUD + server settings.
			pr.Group(func(mr chi.Router) {
				mr.Use(s.requireCapability(auth.CapManageLibrary))
				mr.Get("/adapters/available", s.handleAdaptersAvailable)
				mr.Get("/adapters", s.handleListAdapters)
				mr.Post("/adapters", s.handleCreateAdapter)
				mr.Put("/adapters/{id}", s.handleUpdateAdapter)
				mr.Delete("/adapters/{id}", s.handleDeleteAdapter)
				mr.Post("/adapters/test", s.handleTestAdapter)
				mr.Get("/settings", s.handleGetSettings)
				mr.Get("/engine/index", s.handleIndexStatus)
				mr.Post("/engine/index/rebuild", s.handleIndexRebuild)
				mr.Get("/engine/settings", s.handleGetEngineSettings)
				mr.Put("/engine/settings", s.handlePutEngineSettings)
				mr.Get("/engine/analysis", s.handleAnalysisStatus)
				mr.Post("/engine/analysis/run", s.handleAnalysisRun)
				mr.Get("/discover/settings", s.handleGetDiscoverSettings)
				mr.Put("/discover/settings", s.handlePutDiscoverSettings)
				mr.Put("/settings", s.handlePutSettings)
				mr.Get("/admin/integrations/lastfm", s.handleGetLastfmIntegration)
				mr.Put("/admin/integrations/lastfm", s.handlePutLastfmIntegration)
				mr.Get("/admin/integrations/discord", s.handleGetDiscordIntegration)
				mr.Put("/admin/integrations/discord", s.handlePutDiscordIntegration)
			})

			// download tracks + manage the queue: enqueue create/batch, plus the
			// global queue controls. All require auto-approve (the capability that
			// grants one-click, un-gated downloading).
			pr.Group(func(dr chi.Router) {
				dr.Use(s.requireCapability(auth.CapAutoApprove))
				dr.Post("/downloads/batch", s.handleBatchDownload)
				dr.Post("/downloads", s.handleCreateDownload)
				dr.Post("/downloads/pause", s.handlePauseQueue)
				dr.Post("/downloads/resume", s.handleResumeQueue)
				dr.Post("/downloads/clear", s.handleClearDownloads)
				dr.Post("/downloads/{id}/clear", s.handleClearDownload)
				dr.Post("/downloads/{id}/cancel", s.handleCancelDownload)
				dr.Post("/downloads/{id}/retry", s.handleRetryDownload)
			})

			// create playlists: every playlist WRITE (create/import/mutate).
			pr.Group(func(cr chi.Router) {
				cr.Use(s.requireCapability(auth.CapCreatePlaylists))
				cr.Post("/playlists/import", s.handleImportPlaylistOnce)
				cr.Post("/playlists/import-synced", s.handleImportSyncedPlaylist)
				cr.Post("/playlists", s.handleCreatePlaylist)
				cr.Put("/playlists/{id}", s.handleRenameSyncedPlaylist)
				cr.Post("/playlists/{id}/sync", s.handleSyncNow)
				cr.Post("/playlists/{id}/download-missing", s.handleSyncedDownloadMissing)
				cr.Put("/playlists/{id}/settings", s.handleSyncedSettings)
				cr.Delete("/playlists/{id}", s.handleDeleteSyncedPlaylist)
				cr.Post("/playlists/{id}/tracks", s.handleAddSyncedTrack)
				cr.Delete("/playlists/{id}/tracks", s.handleRemoveSyncedTrack)
				cr.Post("/playlists/{id}/cover", s.handleUploadPlaylistCover)
				cr.Put("/playlists/{id}/tracks/order", s.handleReorderSyncedTracks)
				cr.Post("/playlists/{id}/copy", s.handleCopyPlaylist)
				cr.Get("/playlists/{id}/sharing", s.handleGetPlaylistSharing)
				cr.Put("/playlists/{id}/sharing", s.handlePutPlaylistSharing)
				// Only people who can have a playlist to share get the names.
				cr.Get("/people", s.handlePeople)
			})

			// request music: create/list own/cancel/batch.
			pr.Group(func(rr chi.Router) {
				rr.Use(s.requireCapability(auth.CapRequest))
				rr.Post("/requests", s.handleCreateRequest)
				rr.Post("/requests/batch", s.handleBatchCreateRequests)
				rr.Get("/requests/mine", s.handleListMyRequests)
				rr.Post("/requests/{id}/cancel", s.handleCancelRequest)
			})

			// manage requests: list all + approve/deny.
			pr.Group(func(mr chi.Router) {
				mr.Use(s.requireCapability(auth.CapManageRequests))
				mr.Get("/requests", s.handleListRequests)
				mr.Post("/requests/{id}/approve", s.handleApproveRequest)
				mr.Post("/requests/{id}/deny", s.handleDenyRequest)
			})

			// admin-only: user management
			pr.Group(func(ar chi.Router) {
				ar.Use(s.requireCapability(auth.CapManageUsers))
				ar.Get("/users", s.handleListUsers)
				ar.Post("/users", s.handleCreateUser)
				ar.Patch("/users/{id}", s.handleUpdateUser)
				ar.Delete("/users/{id}", s.handleDeleteUser)
				ar.Post("/users/{id}/password", s.handleAdminResetPassword)
			})

			// admin-only: role management + capability registry
			pr.Group(func(ar chi.Router) {
				ar.Use(s.requireAdmin)
				ar.Get("/roles", s.handleListRoles)
				ar.Post("/roles", s.handleCreateRole)
				ar.Patch("/roles/{id}", s.handleUpdateRole)
				ar.Delete("/roles/{id}", s.handleDeleteRole)
				ar.Get("/capabilities", s.handleCapabilities)
				// registration policy + invites
				ar.Get("/settings/registration", s.handleGetRegistration)
				ar.Patch("/settings/registration", s.handlePatchRegistration)
				ar.Get("/invites", s.handleListInvites)
				ar.Post("/invites", s.handleCreateInvite)
				ar.Delete("/invites/{id}", s.handleDeleteInvite)
			})
		})
	})

	// SPA (embed.FS in prod, Vite proxy in --dev) — must be last.
	s.router.Handle("/*", s.spaHandler())
}

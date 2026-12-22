package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/maxjb-xyz/reverb/internal/analysis"
	"github.com/maxjb-xyz/reverb/internal/analysis/sidecar"
	"github.com/maxjb-xyz/reverb/internal/api"
	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/config"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/discord"
	"github.com/maxjb-xyz/reverb/internal/dj"
	"github.com/maxjb-xyz/reverb/internal/download"
	"github.com/maxjb-xyz/reverb/internal/download/lidarr"
	"github.com/maxjb-xyz/reverb/internal/download/spotdl"
	"github.com/maxjb-xyz/reverb/internal/engine"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/follow"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/library/embedded"
	"github.com/maxjb-xyz/reverb/internal/library/lyrics"
	"github.com/maxjb-xyz/reverb/internal/library/subsonic"
	"github.com/maxjb-xyz/reverb/internal/likes"
	"github.com/maxjb-xyz/reverb/internal/llm"
	anthropicllm "github.com/maxjb-xyz/reverb/internal/llm/anthropic"
	"github.com/maxjb-xyz/reverb/internal/llm/openaichat"
	"github.com/maxjb-xyz/reverb/internal/mixes"
	"github.com/maxjb-xyz/reverb/internal/notification"
	"github.com/maxjb-xyz/reverb/internal/play"
	"github.com/maxjb-xyz/reverb/internal/playback"
	"github.com/maxjb-xyz/reverb/internal/playlistsync"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/request"
	"github.com/maxjb-xyz/reverb/internal/resolver"
	"github.com/maxjb-xyz/reverb/internal/scrobble"
	"github.com/maxjb-xyz/reverb/internal/scrobble/lastfm"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/search/deezer"
	"github.com/maxjb-xyz/reverb/internal/search/spotify"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/store/db"
	"github.com/maxjb-xyz/reverb/internal/taste"
	"github.com/maxjb-xyz/reverb/internal/transcode"
	"github.com/maxjb-xyz/reverb/internal/voice"
	"github.com/maxjb-xyz/reverb/internal/voice/elevenlabs"
	"github.com/maxjb-xyz/reverb/internal/voice/kokoro"
	"github.com/maxjb-xyz/reverb/internal/voice/openaispeech"
	"github.com/maxjb-xyz/reverb/internal/wiring"
)

// djClipCacheSize is how many rendered DJ voice lines are kept on disk.
const djClipCacheSize = 500

func main() {
	log.Printf("reverb %s starting", version)

	// Root context cancelled when main returns, so background goroutines (e.g. the
	// playlist-sync scheduler) shut down with the process.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg, err := config.Load(os.Args[1:], os.Getenv)
	if err != nil {
		log.Fatal(err)
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		log.Fatal(err)
	}

	authSvc := auth.NewService(st.Q(), time.Now)
	// Bootstrap an owner from REVERB_ADMIN_PASSWORD when no users exist yet: stash
	// the hash in the legacy admin_password_hash setting so EnsureSeed below migrates
	// it into the "admin" owner account (single, idempotent code path).
	if cfg.AdminPassword != "" {
		if req, _ := authSvc.IsSetupRequired(context.Background()); req {
			if h, err := auth.HashPassword(cfg.AdminPassword); err == nil {
				_ = st.Q().UpsertSetting(context.Background(), db.UpsertSettingParams{Key: "admin_password_hash", Value: h})
			}
		}
	}
	// Seed system roles + registration-policy defaults, and migrate a legacy
	// single-admin install into an owner account. Idempotent; fail loudly on error.
	if err := authSvc.EnsureSeed(context.Background()); err != nil {
		log.Fatalf("seed identity defaults: %v", err)
	}

	// spotDL is bundled with the image, so present it as a configured downloader
	// out of the box (no manual setup) when none exists yet.
	seedBundledDownloader(context.Background(), st.Q(), os.Getenv)

	// Registries (explicit registration at the composition root — no init() side-effects).
	libraryReg := registry.NewRegistry("library")
	libraryReg.Register("subsonic", func() registry.Plugin { return subsonic.New() })
	searchReg := registry.NewRegistry("search")
	searchReg.Register("spotify", func() registry.Plugin { return spotify.New() })
	searchReg.Register("deezer", func() registry.Plugin { return deezer.New() })
	downloaderReg := registry.NewRegistry("downloader")
	downloaderReg.Register("spotdl", func() registry.Plugin { return spotdl.New() })
	downloaderReg.Register("lidarr", func() registry.Plugin { return lidarr.New() })
	voiceReg := registry.NewRegistry(voice.Type)
	voiceReg.Register("openai-speech", func() registry.Plugin { return openaispeech.New() })
	voiceReg.Register("elevenlabs", func() registry.Plugin { return elevenlabs.New() })
	// The built-in CPU voice shares one runtime (install + worker process) across
	// adapter rebuilds. Nothing is installed until an admin enables it.
	kokoroRT := kokoro.NewRuntime(filepath.Join(filepath.Dir(cfg.DBPath), "kokoro"), os.Getenv)
	defer kokoroRT.Close()
	voiceReg.Register("kokoro", func() registry.Plugin { return kokoro.New(kokoroRT) })
	llmReg := registry.NewRegistry(llm.Type)
	llmReg.Register("anthropic", func() registry.Plugin { return anthropicllm.New() })
	llmReg.Register("openai-chat", func() registry.Plugin { return openaichat.New() })
	analyzerReg := registry.NewRegistry(analysis.Type)
	analyzerReg.Register(sidecar.Name, func() registry.Plugin { return sidecar.New() })
	// Surface the async capability to the admin UI (/adapters/available).
	registry.RegisterCapability("async", func(p registry.Plugin) bool {
		_, ok := p.(download.AsyncDownloader)
		return ok
	})
	// grain:album removed: granularity info is now exposed directly on the adapter
	// instance DTO via SupportedGranularities and Granularities fields.

	// EventBus backs both the WS endpoint and the Manager's typed events.
	bus := events.New()

	// Request system: service + tracker. The tracker subscribes to the stable bus
	// (survives download-manager reloads). Start before any API traffic.
	reqSvc := request.NewService(st.Q(), bus, time.Now)
	tracker := request.NewTracker(reqSvc, bus)
	tracker.Start(ctx)
	defer tracker.Stop()

	// Notification system: service + notifier. The notifier listens on the same bus
	// for request lifecycle events and fans out in-app notifications.
	notifSvc := notification.NewService(st.Q(), time.Now)
	notifier := notification.NewNotifier(bus, notifSvc, &authManagerLister{svc: authSvc})
	notifier.Start(ctx)
	defer notifier.Stop()

	dirty := &atomicDirty{}

	// The Builder constructs the active library/search/download services from the
	// current enabled adapter_instance rows. It is used for the initial build here
	// and reused by the API server to rebuild live on any adapter mutation.
	builder := wiring.NewBuilder(
		libraryReg, searchReg, downloaderReg,
		st.Q(), st, bus, download.RealClock{}, os.Getenv,
		filepath.Dir(cfg.DBPath),
	)

	// P2 construction order: reloader → resolver → SetResolverProvider → Build.
	//
	// The reloader owns the live-matcher atomic holder. It is created BEFORE Build
	// so we can construct the resolver singleton against it (the provider reads the
	// holder per-resolve; the holder is empty until publishMatcher below, which is
	// fine — live services only call Resolve at runtime, after the matcher is up).
	//
	// The resolverProvider func is set on the Builder BEFORE the first Build call so
	// that download.Manager and playlistsync.Service (both constructed inside Build)
	// receive the resolver dep. They do NOT call it during Build — Tasks 3-5 add the
	// actual Resolve/RefreshLinked call sites. The matcher-provider seam is unchanged:
	// the resolver still reads s.matcher() per-resolve for hot-reload correctness.
	reloader := newServiceReloader(builder)
	resolverSvc := resolver.NewService(st.Q(), reloader.matcherProvider(), time.Now)
	builder.SetResolverProvider(func() wiring.BindingResolver { return resolverSvc })

	// P2 Task 3: catalogSvc is backend-independent (st.Q() + time + uuid only) so it
	// is constructed BEFORE builder.Build and injected into the Manager via
	// SetCanonicalMinter AFTER Build returns the Manager. catalogSvc is used as both
	// the download.CanonicalMinter and the play/stats service dependency below.
	catalogSvc := catalog.NewService(st.Q(), time.Now, uuid.NewString)
	// P2 Task 5: wire catalogSvc as the CanonicalMinter for the sync service so that
	// AddTrack mints stable catalog ids for library-source tracks at persist time.
	// Must be set BEFORE Build so BuildSyncService picks it up via b.canonicalMinter.
	builder.SetCanonicalMinter(catalogSvc)
	builder.SetDownloadCheck(func(ctx context.Context, userID string) bool {
		u, err := authSvc.UserByID(ctx, userID)
		return err == nil && u.Has(auth.CapAutoApprove)
	})
	builder.SetVoiceRegistry(voiceReg)
	builder.SetLLMRegistry(llmReg)
	builder.SetAnalyzerRegistry(analyzerReg)

	// The DJ's voice. Rendered clips are cached under the data dir and survive
	// voice changes (they are keyed on the voice), so the cache is boot-bound.
	voiceSvc := voice.NewService(voice.NewCache(filepath.Join(filepath.Dir(cfg.DBPath), "dj-voice"), djClipCacheSize))
	reloader.voice = voiceSvc
	llmSvc := llm.NewService()
	reloader.llm = llmSvc
	analysisSvc := analysis.NewService(st.Q(), libraryAudio(reloader.servicesProvider()), time.Now)
	reloader.analysis = analysisSvc

	bundle, err := builder.Build(context.Background())
	if err != nil {
		log.Fatal(err)
	}

	// Publish the boot matcher (may be nil when no library is configured) into the
	// live-matcher holder so the resolver singleton sees it on its first call.
	// Matches the pre-P2 behaviour (publishMatcher was called here before the reorder).
	reloader.publishMatcher(bundle.Matcher)
	voiceSvc.Set(bundle.Voice)
	llmSvc.Set(bundle.LLM)
	analysisSvc.Set(bundle.Analyzer)
	reloader.publishServices(bundle)

	// Recommendation index: the library's tracks with genres/years, plus the
	// artist-similarity map from search sources. Follows hot-reloads through
	// the reloader's live services; re-runs when the library changes.
	// Deezer needs no account, so the engine can use it for similar artists
	// and new songs even when it isn't a search source (admins can switch
	// that off).
	engineDeezer := deezer.New()
	_ = engineDeezer.Init(nil)
	engineLive := engineSources(reloader.servicesProvider(), engineDeezer, engineDeezerOn(st.Q().GetSetting))
	indexSvc := libindex.New(st.DB(), engineLive, time.Now, libindex.Options{
		Backend:  reloader.libraryIdentity,
		OnChange: func() { bus.Publish(events.Event{Topic: libindex.TopicIndexed, Payload: struct{}{}}) },
	})
	// Followed artists: asks the enabled search sources about new releases once
	// a day per artist. It never downloads anything.
	followSvc := follow.New(st.DB(), follow.Live(reloader.servicesProvider()), bus, time.Now, follow.Options{})
	followSvc.Start(ctx, 4*time.Minute, 10*time.Minute)
	reloader.onReload = func() {
		indexSvc.Kick()
		followSvc.SourcesChanged()
	}
	libChanged := make(chan struct{}, 1)
	{
		evs, _ := bus.Subscribe(download.TopicLibraryUpdate)
		go func() {
			for range evs {
				// Search asks the library itself until the index has caught up.
				indexSvc.MarkStale()
				select {
				case libChanged <- struct{}{}:
				default:
				}
			}
		}()
	}
	// Likes and taste keep each other in step: a like lifts a song's score, and
	// a thumbs-down takes the like away.
	tasteSvc := taste.NewService(st.Q(), catalogSvc, time.Now, uuid.NewString)
	likesSvc := likes.New(likes.Deps{
		DB: st.DB(), Catalog: catalogSvc, Index: indexSvc, Taste: tasteSvc, Bus: bus, Now: time.Now, NewID: uuid.NewString,
	})
	tasteSvc.SetLikes(likesSvc)
	indexSvc.OnIndexed(func() { likesSvc.ReconcileAll(ctx) })
	indexSvc.Start(ctx, libChanged, 45*time.Second, 6*time.Hour)

	// Start the bundled-library supervisor (no-op in external mode).
	if bundle.Supervisor != nil {
		bundle.Supervisor.Start()
	}

	if bundle.Manager != nil {
		// Task 3: inject the canonical minter so the Manager mints stable catalog ids
		// at link time (BackfillUnlinked / runScan). Nil-safe if catalogSvc is nil.
		bundle.Manager.SetCanonicalMinter(catalogSvc)
		bundle.Manager.Start()
		defer bundle.Manager.Stop()
	}

	// Re-run the backfill after the bundled Navidrome reports ready so that the
	// boot-race (backfill at Start() fires before Navidrome is serving) is healed.
	if bundle.Supervisor != nil && bundle.Manager != nil {
		go waitReadyThenBackfill(ctx, bundle.Supervisor.Ready, bundle.Manager.BackfillUnlinked)
	}
	// Index as soon as the bundled library is actually serving.
	if bundle.Supervisor != nil {
		go whenReady(ctx, bundle.Supervisor.Ready, indexSvc.Kick)
	}

	// Start the playlist-sync scheduler when a sync service is configured. It ticks
	// every 15 minutes, syncing due playlists, and stops when ctx is cancelled.
	if bundle.Sync != nil {
		go playlistsync.NewScheduler(bundle.Sync, 15*time.Minute).Run(ctx)
		// One-time migration: copy existing Navidrome playlists into managed playlists.
		// Runs in the background so startup is not blocked; guarded by a settings flag.
		// With the built-in library, wait until it answers.
		migrate := func() {
			if err := bundle.Sync.MigrateLibraryPlaylists(ctx); err != nil {
				log.Printf("WARNING: library playlist migration: %v", err)
			}
		}
		if bundle.Supervisor != nil {
			go whenReady(ctx, bundle.Supervisor.Ready, migrate)
		} else {
			go migrate()
		}
	}

	// catalogSvc is already constructed above (before Build) and injected into the Manager.
	playSvc := play.NewService(st.Q(), catalogSvc, time.Now, uuid.NewString)
	statsSvc := play.NewStats(st.Q())
	engineSvc := engine.New(st.Q(), tasteSvc, indexSvc, func() []search.ArtistTopTracksProvider {
		_, sources := engineLive()
		var out []search.ArtistTopTracksProvider
		for _, src := range sources {
			if p, ok := src.(search.ArtistTopTracksProvider); ok {
				out = append(out, p)
			}
		}
		return out
	}, time.Now, nil, engine.DefaultOptions)
	mixSvc := mixes.New(st.Q(), engineSvc, tasteSvc, indexSvc, time.Now, uuid.NewString)
	discoverSvc := newDiscoverService(st.Q(), engineSvc, reloader)
	discoverSvc.Start(ctx, 2*time.Minute, time.Hour)
	// Optional audio analysis: idle unless an analyzer is configured.
	engineSvc.SetSonic(analysisSvc)
	analysisSvc.Start(ctx, 3*time.Minute, 30*time.Minute)

	// Scrobbling: cfg() reads app key/secret from settings on every call so that
	// admin changes (Task 5 UI) take effect without a restart.
	scrobbleCfg := func() scrobble.Creds {
		ctx := context.Background()
		key, _ := st.Q().GetSetting(ctx, "scrobble:lastfm:api_key")
		secret, _ := st.Q().GetSetting(ctx, "scrobble:lastfm:api_secret")
		return scrobble.Creds{APIKey: key, APISecret: secret}
	}
	scrobbleSvc := scrobble.NewService(st.Q(), lastfm.New(), scrobbleCfg, time.Now, uuid.NewString)
	go scrobbleSvc.RunWorker(ctx, 30*time.Second)

	// Account-level playback sessions (devices + the active one's state).
	// The state is saved to the settings table every 15s and on shutdown.
	playbackHub := playback.NewHub(playback.NewSettingsStore(
		func(ctx context.Context, key string) (string, error) { return st.Q().GetSetting(ctx, key) },
		func(ctx context.Context, key, value string) error {
			return st.Q().SavePlaybackState(ctx, db.SavePlaybackStateParams{Key: key, Value: value})
		},
	), time.Now, nil)
	go playbackHub.Run(ctx, 15*time.Second)

	// The optional Discord bot: a device on each linked account's session.
	// It starts once an admin saves a bot token (or REVERB_DISCORD_TOKEN).
	discordSettings := settingsKV{q: st.Q()}
	discordLinks := discord.NewLinks(discordSettings, time.Now)
	// The bot reads the live library so admin changes apply without a restart.
	discordLib := liveLibrary{get: reloader.servicesProvider()}
	discordCore := &discord.Core{
		Hub:     playbackHub,
		Links:   discordLinks,
		Library: discordLib,
		Opener:  &discord.FFmpegOpener{Library: discordLib, Path: os.Getenv("REVERB_FFMPEG_PATH")},
		Users: func(ctx context.Context, userID string) (string, bool) {
			u, err := st.Q().GetUserByID(ctx, userID)
			if err != nil || u.Disabled != 0 {
				return "", false
			}
			return u.Username, true
		},
	}
	discordSvc := &discord.Service{Core: discordCore, EnvToken: os.Getenv("REVERB_DISCORD_TOKEN")}

	deps := api.Deps{
		Auth:          authSvc,
		Playback:      playbackHub,
		DiscordLinks:  discordLinks,
		Library:       bundle.Library,
		Lib:           libraryReg,
		Search:        searchReg,
		Downloader:    downloaderReg,
		VoiceReg:      voiceReg,
		Voice:         voiceSvc,
		LLMReg:        llmReg,
		AnalyzerReg:   analyzerReg,
		Analysis:      analysisSvc,
		LLM:           llmSvc,
		DJCatalog:     dj.NewCachedCatalog(dj.NewLibraryCatalog(st.Q()), 5*time.Minute, time.Now),
		Adapters:      st.Q(),
		PlaylistOwner: st.Q(),
		Events:        bus,
		ConfigDirty:   dirty,
		Reload:        reloader,
		Dev:           cfg.Dev,
		Version:       version,
		DataDir:       filepath.Dir(cfg.DBPath),
		Requests:      reqSvc,
		Notifications: notifSvc,
		Resolver:      resolverSvc,
		Play:          playSvc,
		Stats:         statsSvc,
		Scrobble:      scrobbleSvc,
		Taste:         tasteSvc,
		Likes:         likesSvc,
		LibIndex:      indexSvc,
		Engine:        engineSvc,
		Mixes:         mixSvc,
		Discover:      discoverSvc,
		Follow:        followSvc,
		Lyrics: &lyrics.Service{
			Store: st.Q(),
			Client: &lyrics.LRCLibClient{
				UserAgent: "Reverb/" + version + " (https://github.com/maxjb-xyz/reverb)",
			},
		},
	}
	// Guard against the "non-nil interface wrapping a nil pointer" trap: only set
	// the interface fields when the concrete service is actually present.
	if bundle.Aggregator != nil {
		deps.SearchAggregator = bundle.Aggregator
	}
	if bundle.Coverage != nil {
		deps.Coverage = bundle.Coverage
	}
	if bundle.Manager != nil {
		deps.Downloads = bundle.Manager
	}
	if bundle.Sync != nil {
		deps.Sync = bundle.Sync
	}
	if bundle.Supervisor != nil {
		sup := bundle.Supervisor
		// LibraryStatus closure and supervisor are boot-bound: backend-mode changes are
		// restart-only, so bundle is immutable after wiring. The unsynchronised
		// bundle.Library read below is safe — the bundle is never mutated post-boot.
		deps.LibraryStatus = func() (string, string) {
			h := sup.Health()
			if h == embedded.HealthExternal {
				if bundle.Library != nil {
					return "external", "ready"
				}
				return "external", "unconfigured"
			}
			return "built-in", string(h)
		}
	}
	deps.Discord = discordSvc
	// Lower streaming qualities. Without a cache everyone gets the original.
	if maxBytes := transcode.CacheBytes(os.Getenv("REVERB_TRANSCODE_CACHE_MB")); maxBytes > 0 {
		tc, err := transcode.New(transcode.Options{
			Dir:      filepath.Join(filepath.Dir(cfg.DBPath), "transcodes"),
			MaxBytes: maxBytes,
			Encode:   transcode.FFmpeg(os.Getenv("REVERB_FFMPEG_PATH")),
		})
		if err != nil {
			log.Printf("WARNING: transcode cache unavailable, streaming originals: %v", err)
		} else {
			defer tc.Close()
			deps.Transcode = tc
		}
	}
	srv := api.NewServer(deps)
	// /request goes through the API's request path (roles, quota,
	// auto-approve); set before the bot connects.
	discordCore.Requests = srv.DiscordRequester()
	go func() {
		tok, _ := st.Q().GetSetting(ctx, api.KeyDiscordToken)
		if err := discordSvc.Apply(ctx, tok); err != nil {
			log.Printf("discord bot: %v", err)
		}
	}()

	addr := fmt.Sprintf(":%d", cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("reverb listening on %s (dev=%v)", addr, cfg.Dev)

	stop := make(chan struct{})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-sig; close(stop) }()

	httpSrv := newHTTPServer(srv.Handler())
	if err := serveWithShutdown(httpSrv, ln, stop, func(ctx context.Context) error {
		// Keep where everyone was in their queue.
		discordSvc.Stop()
		playbackHub.Shutdown()
		cancel() // stop the background jobs before the database closes
		if bundle.Supervisor != nil {
			return bundle.Supervisor.Shutdown(ctx)
		}
		return nil
	}); err != nil {
		log.Fatal(err)
	}
}

// authManagerLister adapts auth.Service to notification.AuthLister.
// It enumerates users whose role carries the manage_requests capability.
type authManagerLister struct {
	svc *auth.Service
}

func (a *authManagerLister) ListManagerIDs(ctx context.Context) ([]string, error) {
	roles, err := a.svc.ListRoles(ctx)
	if err != nil {
		return nil, err
	}
	managerRoles := make(map[string]bool)
	for _, r := range roles {
		for _, cap := range r.Capabilities {
			if cap == auth.CapManageRequests {
				managerRoles[r.ID] = true
				break
			}
		}
	}
	users, err := a.svc.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, u := range users {
		if !u.Disabled && managerRoles[u.RoleID] {
			ids = append(ids, u.ID)
		}
	}
	return ids, nil
}

// settingsKV adapts the settings table to discord.Settings.
type settingsKV struct{ q *db.Queries }

func (k settingsKV) Get(ctx context.Context, key string) (string, error) {
	return k.q.GetSetting(ctx, key)
}

func (k settingsKV) Put(ctx context.Context, key, value string) error {
	return k.q.UpsertSetting(ctx, db.UpsertSettingParams{Key: key, Value: value})
}

// liveLibrary is the current library adapter (it changes when an admin edits
// the library settings), for the Discord bot.
type liveLibrary struct {
	get func() (library.LibraryAdapter, []search.SearchSource)
}

var errNoLibrary = errors.New("no library configured")

func (l liveLibrary) Search(ctx context.Context, q string, types []core.EntityType) (core.SearchResults, error) {
	lib, _ := l.get()
	if lib == nil {
		return core.SearchResults{}, errNoLibrary
	}
	return lib.Search(ctx, q, types)
}

func (l liveLibrary) Stream(ctx context.Context, trackID string, opts core.StreamOpts, rangeHeader string) (core.StreamHandle, error) {
	lib, _ := l.get()
	if lib == nil {
		return core.StreamHandle{}, errNoLibrary
	}
	return lib.Stream(ctx, trackID, opts, rangeHeader)
}

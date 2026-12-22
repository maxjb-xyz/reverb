// Package libindex keeps the local index of the library — every track with its
// artist, genres, year and added date — which library search, the client
// change feed and the recommendation engine read, and the artist-similarity map ("fans of X also play Y") fetched from external
// sources such as Deezer. The index is
// derived: it is rebuilt from the library adapter, never the source of record.
package libindex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/matching"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// SimilarSource is a search source that can resolve an artist and list
// similar artists. Deezer satisfies it.
type SimilarSource interface {
	Name() string
	Search(ctx context.Context, q string, t core.EntityType) ([]core.ExternalResult, error)
	search.SimilarArtistsProvider
}

// Live returns the currently wired library and search sources. Called on
// every run so the index follows adapter hot-reloads.
type Live func() (library.LibraryAdapter, []search.SearchSource)

// SettingDeezer switches Deezer as a recommendation input when it isn't an
// enabled search source: "off" turns it off, anything else leaves it on.
const SettingDeezer = "engine_deezer"

// TopicIndexed is published once the index has taken in a change to the
// library, so lists served from it are worth fetching again.
const TopicIndexed = "library.indexed"

// ErrNoWalker is returned when the library adapter can't list its tracks.
var ErrNoWalker = errors.New("libindex: library adapter cannot list tracks")

// ErrBusy is returned when a run is already in progress.
var ErrBusy = errors.New("libindex: already running")

// Status describes the index for the settings screen and the engine.
type Status struct {
	Running            bool  `json:"running"`
	Tracks             int64 `json:"tracks"`
	Artists            int64 `json:"artists"`
	ArtistsWithSimilar int64 `json:"artistsWithSimilar"`
	// SimilarSources names the sources the similarity map is built from
	// (empty: nothing can look up similar artists).
	SimilarSources []string `json:"similarSources"`
	LastIndexedAt  int64    `json:"lastIndexedAt"`
	LastError      string   `json:"lastError,omitempty"`
}

// Options tunes the service. Zero values take the defaults.
type Options struct {
	SimilarTTL   time.Duration // refetch an artist's similar list after this long (30 days)
	SimilarLimit int           // similar artists stored per artist (25)
	Pace         time.Duration // pause between external calls (250 ms; Deezer allows 50 per 5 s)
	BatchPerRun  int           // artists refreshed per run (500)
	// TombstoneTTL is how long a deletion stays in the change feed (90 days).
	// A client away for longer starts over.
	TombstoneTTL time.Duration
	// ChangeDelay is the wait after a library change before re-indexing (5 s),
	// so changes close together share one run.
	ChangeDelay time.Duration
	// PollEvery is how often the library is asked whether it was scanned (1 min).
	PollEvery time.Duration
	// Backend names the live library; track ids from one backend mean nothing
	// in another. Nil: there is only ever one.
	Backend func() string
	// OnChange is called after a rebuild that changed the index. It must not
	// block. May be nil.
	OnChange func()
}

// Service builds and serves the index.
type Service struct {
	sqldb *sql.DB
	q     *db.Queries
	live  Live
	now   func() time.Time
	opt   Options
	sleep func(context.Context, time.Duration) error

	kick chan struct{}

	onIndexed func()

	mu      sync.Mutex
	running bool
	lastAt  int64
	lastErr string
	// partial: the last run met a library still being scanned for the first time.
	partial bool
	// The library is known to have changed staleWant times; the index has
	// caught up with staleHave of them.
	staleWant, staleHave int64

	wordsMu sync.Mutex
	words   *vocabulary

	moodsMu sync.Mutex
	moods   *moodSet
}

// New constructs a Service over the app database.
func New(sqldb *sql.DB, live Live, now func() time.Time, opt Options) *Service {
	if opt.SimilarTTL <= 0 {
		opt.SimilarTTL = 30 * 24 * time.Hour
	}
	if opt.SimilarLimit <= 0 {
		opt.SimilarLimit = 25
	}
	if opt.Pace < 0 {
		opt.Pace = 0
	} else if opt.Pace == 0 {
		opt.Pace = 250 * time.Millisecond
	}
	if opt.BatchPerRun <= 0 {
		opt.BatchPerRun = 500
	}
	if opt.TombstoneTTL <= 0 {
		opt.TombstoneTTL = 90 * 24 * time.Hour
	}
	if opt.ChangeDelay <= 0 {
		opt.ChangeDelay = 5 * time.Second
	}
	if opt.PollEvery <= 0 {
		opt.PollEvery = time.Minute
	}
	return &Service{sqldb: sqldb, q: db.New(sqldb), live: live, now: now, opt: opt, sleep: sleepCtx, kick: make(chan struct{}, 1)}
}

// Kick asks the background loop (see Start) to run soon, e.g. after the
// library or search adapters were reconfigured. Never blocks.
func (s *Service) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// OnIndexed calls fn after every successful rebuild. Set it before Start.
func (s *Service) OnIndexed(fn func()) { s.onIndexed = fn }

// MarkStale records that the library just changed, so the index is behind
// until the next complete rebuild. Search uses it to stay current.
func (s *Service) MarkStale() {
	s.mu.Lock()
	s.staleWant++
	s.mu.Unlock()
}

// Stale reports whether the library is known to be ahead of the index.
func (s *Service) Stale() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.staleHave < s.staleWant
}

func (s *Service) backend() string {
	if s.opt.Backend == nil {
		return ""
	}
	return s.opt.Backend()
}

// NoPace disables the pause between external calls (tests).
func (s *Service) NoPace() *Service {
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return s
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Run rebuilds the track index, then refreshes the similarity map. It returns
// ErrBusy if a run is already in progress.
func (s *Service) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return ErrBusy
	}
	s.running = true
	s.mu.Unlock()

	err := s.rebuild(ctx)
	partial := errors.Is(err, errPartial)
	if partial {
		err = nil
	} else if err == nil {
		if s.onIndexed != nil {
			s.onIndexed()
		}
		var n int
		n, err = s.refreshSimilar(ctx)
		if n > 0 {
			log.Printf("libindex: looked up similar artists for %d artists", n)
		}
	}

	s.mu.Lock()
	s.running = false
	s.partial = partial
	if err != nil {
		s.lastErr = err.Error()
	} else {
		s.lastErr = ""
	}
	s.mu.Unlock()
	return err
}

// Status reports the index state.
func (s *Service) Status(ctx context.Context) (Status, error) {
	s.mu.Lock()
	st := Status{Running: s.running, LastIndexedAt: s.lastAt, LastError: s.lastErr}
	s.mu.Unlock()
	st.SimilarSources = []string{}
	if _, sources := s.live(); sources != nil {
		for _, src := range sources {
			if ss, ok := src.(SimilarSource); ok {
				st.SimilarSources = append(st.SimilarSources, ss.Name())
			}
		}
	}
	c, err := s.q.CountLibraryIndex(ctx)
	if err != nil {
		return st, err
	}
	st.Tracks, st.Artists = c.Tracks, c.Artists
	st.ArtistsWithSimilar, err = s.q.CountArtistsWithSimilar(ctx)
	return st, err
}

// refreshSimilar fetches similar artists for library artists whose entry is
// missing or stale, for every source that supports it. Returns how many
// artists were refreshed.
func (s *Service) refreshSimilar(ctx context.Context) (int, error) {
	_, sources := s.live()
	done := 0
	for _, src := range sources {
		ss, ok := src.(SimilarSource)
		if !ok {
			continue
		}
		n, err := s.refreshSource(ctx, ss)
		done += n
		if err != nil {
			return done, err
		}
	}
	return done, nil
}

func (s *Service) refreshSource(ctx context.Context, src SimilarSource) (int, error) {
	cutoff := s.now().Add(-s.opt.SimilarTTL).Unix()
	rows, err := s.q.ListArtistsNeedingSimilar(ctx, db.ListArtistsNeedingSimilarParams{
		Source: src.Name(), FetchedAt: cutoff, Limit: int64(s.opt.BatchPerRun),
	})
	if err != nil {
		return 0, err
	}
	done := 0
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return done, err
		}
		if s.Stale() || len(s.kick) > 0 {
			return done, nil // re-indexing the library comes first; the next run goes on here
		}
		if err := s.refreshArtist(ctx, src, row.ArtistKey, row.Name); err != nil {
			// One artist failing (rate limit, odd name) must not stop the map.
			log.Printf("libindex: %s similar artists for %q: %v", src.Name(), row.Name, err)
			continue
		}
		done++
	}
	return done, nil
}

// refreshArtist resolves one library artist on src and stores its similar
// artists. "No confident match" is recorded too, so it isn't retried until
// the TTL passes.
func (s *Service) refreshArtist(ctx context.Context, src SimilarSource, key, name string) error {
	now := s.now().Unix()
	if err := s.sleep(ctx, s.opt.Pace); err != nil {
		return err
	}
	cands, err := src.Search(ctx, name, core.EntityArtist)
	if err != nil {
		return err
	}
	extID, extName := "", ""
	for _, c := range cands {
		if matching.ArtistKey(c.Title) == key {
			extID, extName = c.ExternalID, c.Title
			break
		}
	}
	if err := s.q.UpsertArtistExternal(ctx, db.UpsertArtistExternalParams{
		ArtistKey: key, Source: src.Name(), ExternalID: extID, Name: extName, FetchedAt: now,
	}); err != nil {
		return err
	}
	if extID == "" {
		return nil
	}
	if err := s.sleep(ctx, s.opt.Pace); err != nil {
		return err
	}
	similar, err := src.SimilarArtists(ctx, extID, s.opt.SimilarLimit)
	if err != nil {
		return err
	}
	tx, err := s.sqldb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.DeleteArtistSimilar(ctx, db.DeleteArtistSimilarParams{ArtistKey: key, Source: src.Name()}); err != nil {
		return err
	}
	for i, a := range similar {
		sk := matching.ArtistKey(a.Name)
		if sk == "" || sk == key {
			continue
		}
		if err := q.InsertArtistSimilar(ctx, db.InsertArtistSimilarParams{
			ArtistKey: key, Source: src.Name(), SimilarKey: sk, SimilarName: a.Name,
			SimilarExternalID: a.ExternalID, SimilarImage: a.CoverURL, Rank: int64(i), FetchedAt: now,
		}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SimilarArtist is one entry of an artist's similarity list.
type SimilarArtist struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	ExternalID  string `json:"externalId,omitempty"`
	ImageURL    string `json:"imageUrl,omitempty"`
	Rank        int    `json:"rank"`
	OwnedTracks int    `json:"ownedTracks"`
	// LibraryArtistID is set when the artist is in the library.
	LibraryArtistID string `json:"libraryArtistId,omitempty"`
}

// Similar returns the stored similar artists for an artist key, best first,
// merged across sources (an artist listed by two sources keeps its best rank).
func (s *Service) Similar(ctx context.Context, artistKey string) ([]SimilarArtist, error) {
	rows, err := s.q.ListSimilarArtists(ctx, artistKey)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]SimilarArtist, 0, len(rows))
	for _, r := range rows {
		if seen[r.SimilarKey] {
			continue
		}
		seen[r.SimilarKey] = true
		out = append(out, SimilarArtist{
			Key: r.SimilarKey, Name: r.SimilarName, Source: r.Source, ExternalID: r.SimilarExternalID,
			ImageURL: r.SimilarImage, Rank: int(r.Rank), OwnedTracks: int(r.OwnedTracks), LibraryArtistID: r.LibraryArtistID,
		})
	}
	return out, nil
}

// scanStamp describes the library's last finished scan; it changes when the
// library was scanned again. Empty while a scan runs or when unknown.
func (s *Service) scanStamp(ctx context.Context) string {
	lib, _ := s.live()
	if _, ok := lib.(library.TrackWalker); !ok {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	st, err := lib.ScanStatus(ctx)
	if err != nil || st.Scanning {
		return ""
	}
	return fmt.Sprintf("%d %s", st.Count, st.LastScan)
}

// Start runs the index in the background: once shortly after boot, again soon
// after the library changes (told through libraryChanged, or noticed because
// the library was scanned), and on a fixed interval so the similarity map
// keeps filling in. libraryChanged may be nil.
func (s *Service) Start(ctx context.Context, libraryChanged <-chan struct{}, initialDelay, interval time.Duration) {
	go func() {
		due := time.Now().Add(initialDelay)
		timer := time.NewTimer(initialDelay)
		defer timer.Stop()
		// arm brings the next run forward to d from now. It never puts one off,
		// so a steady stream of changes can't starve the index.
		arm := func(d time.Duration) {
			at := time.Now().Add(d)
			if !due.IsZero() && due.Before(at) {
				return
			}
			due = at
			timer.Reset(d)
		}
		stamp := ""
		poll := time.NewTicker(s.opt.PollEvery)
		defer poll.Stop()
		run := func() {
			stamp = s.scanStamp(ctx)
			err := s.Run(ctx)
			if err != nil && !errors.Is(err, ErrBusy) && ctx.Err() == nil {
				log.Printf("libindex: %v", err)
			}
			switch {
			case errors.Is(err, ErrBusy):
				// A run somebody asked for is going on. It may have started
				// before whatever this one was for, so come back after it.
				arm(s.opt.ChangeDelay)
			case err != nil && s.Stale():
				arm(time.Minute)
			}
			// Until the first scan is over, look for its end more often.
			s.mu.Lock()
			partial := s.partial
			s.mu.Unlock()
			if partial {
				poll.Reset(min(s.opt.ChangeDelay, s.opt.PollEvery))
			} else {
				poll.Reset(s.opt.PollEvery)
			}
		}
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				due = time.Time{}
				run()
			case <-tick.C:
				run()
			case <-s.kick:
				run()
			case <-poll.C:
				if st := s.scanStamp(ctx); st != "" && st != stamp {
					run()
				}
			case _, ok := <-libraryChanged:
				if !ok {
					libraryChanged = nil
					continue
				}
				arm(s.opt.ChangeDelay)
			}
		}
	}()
}

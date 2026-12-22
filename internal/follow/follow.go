// Package follow lets users follow artists and tells them about new releases.
//
// An artist is followed under an identity of its own (followed_artists), not a
// library id or a source's id, so it survives a new library backend and works
// for artists the library doesn't have. followed_artist_sources says who that
// artist is on each search source.
//
// A background check (see checker.go) asks each source about each followed
// artist once a day, however many people follow them. Following never
// downloads anything.
package follow

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/coverage"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/matching"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// Source is a search source that can list an artist's releases.
type Source interface {
	Name() string
	coverage.DiscoSource
}

// Live returns the currently wired library and search sources. Called on
// every use, so follows keep up with adapter changes.
type Live func() (library.LibraryAdapter, []search.SearchSource)

// Publisher sends live events to connected clients. *events.Bus satisfies it.
type Publisher interface{ Publish(events.Event) }

var (
	// ErrSource is returned for a source that isn't set up.
	ErrSource = errors.New("follow: that source is not set up")
	// ErrUpstream wraps a failed lookup at the library or a source.
	ErrUpstream = errors.New("follow: could not look up the artist")
)

// SourceLibrary is the source name of library artists.
const SourceLibrary = "library"

// Options tunes the service. Zero values take the defaults.
type Options struct {
	Interval   time.Duration // between checks of one artist on one source (24 h, give or take 10%)
	Pace       time.Duration // pause before each external call (1 s)
	Batch      int           // artists checked per source per run (60)
	Recent     time.Duration // how old a release may be and still be news (30 days)
	RecentMax  time.Duration // the same after a source was unreachable for a while (60 days)
	FeedWindow time.Duration // how far back the "new releases" list goes (60 days)
	NotifyGap  time.Duration // least time between two notifications to one user (6 h)
}

// Service manages follows and checks for new releases.
type Service struct {
	sqldb *sql.DB
	q     *db.Queries
	live  Live
	bus   Publisher
	now   func() time.Time
	opt   Options

	sleep  func(context.Context, time.Duration) error
	jitter func() float64 // 0 to 1

	kick chan struct{}

	mu    sync.Mutex // guards picking or creating a followed_artists row
	runMu sync.Mutex // one run at a time
	down  map[string]*outage

	// changed is set when the sources were set up differently, so past
	// failures say nothing about them now.
	changed atomic.Bool
}

// New constructs a Service over the app database. bus may be nil.
func New(sqldb *sql.DB, live Live, bus Publisher, now func() time.Time, opt Options) *Service {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	const day = 24 * time.Hour
	def(&opt.Interval, day)
	def(&opt.Pace, time.Second)
	def(&opt.Recent, 30*day)
	def(&opt.RecentMax, 60*day)
	def(&opt.FeedWindow, 60*day)
	def(&opt.NotifyGap, 6*time.Hour)
	if opt.Batch <= 0 {
		opt.Batch = 60
	}
	return &Service{
		sqldb: sqldb, q: db.New(sqldb), live: live, bus: bus, now: now, opt: opt,
		sleep: sleepCtx, jitter: rand.Float64, kick: make(chan struct{}, 1), down: map[string]*outage{},
	}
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

// Kick asks the background loop to check what is due soon. Never blocks.
func (s *Service) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// SourcesChanged tells the service that an admin changed the library or search
// sources: failing sources get a fresh start, new ones are asked soon.
func (s *Service) SourcesChanged() {
	s.changed.Store(true)
	s.Kick()
}

// Artist is a followed artist.
type Artist struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Source and ExternalID open the artist page: the library's when the
	// artist is in it, else a search source's. Empty when neither has them now.
	Source     string `json:"source,omitempty"`
	ExternalID string `json:"externalId,omitempty"`
	CoverURL   string `json:"coverUrl,omitempty"`
	CoverArtID string `json:"coverArtId,omitempty"`
	FollowedAt int64  `json:"followedAt"`
}

// Status says whether a user follows an artist.
type Status struct {
	Following bool `json:"following"`
	// ID is the followed artist, to unfollow by. Empty when not following.
	ID string `json:"id,omitempty"`
}

// Prefs are a user's settings for followed artists.
type Prefs struct {
	// Notify: send a notification about new releases.
	Notify bool `json:"notify"`
}

func artistKey(name string) string {
	if k := matching.ArtistKey(name); k != "" {
		return k
	}
	return strings.ToLower(strings.TrimSpace(name)) // "!!!" and the like
}

// sources returns the live sources that can list releases, in their order.
func (s *Service) sources() []Source {
	_, live := s.live()
	var out []Source
	for _, src := range live {
		if fs, ok := src.(Source); ok {
			out = append(out, fs)
		}
	}
	return out
}

func (s *Service) source(name string) (Source, error) {
	for _, src := range s.sources() {
		if src.Name() == name {
			return src, nil
		}
	}
	return nil, ErrSource
}

func upstream(err error) error { return errors.Join(ErrUpstream, err) }

// profile looks up an artist's name and picture where the user found them.
func (s *Service) profile(ctx context.Context, source, id string) (name, cover string, err error) {
	if source == SourceLibrary {
		lib, _ := s.live()
		if lib == nil {
			return "", "", ErrSource
		}
		a, err := lib.GetArtist(ctx, id)
		if err != nil {
			return "", "", upstream(err)
		}
		return a.Name, "", nil
	}
	src, err := s.source(source)
	if err != nil {
		return "", "", err
	}
	a, err := src.GetArtist(ctx, id)
	if err != nil {
		return "", "", upstream(err)
	}
	return a.Name, a.CoverURL, nil
}

// libraryLinks returns who Reverb already takes a library artist to be on each
// source (source → external id), the same way the artist page does.
func (s *Service) libraryLinks(ctx context.Context, libraryID, key string) (map[string]string, error) {
	out := map[string]string{}
	exts, err := s.q.ListArtistExternalsByKeys(ctx, []string{key})
	if err != nil {
		return nil, err
	}
	for _, e := range exts {
		out[e.Source] = e.ExternalID
	}
	maps, err := s.q.ListArtistExternalMaps(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	for _, m := range maps {
		if m.ExternalArtistID != "" {
			out[m.Source] = m.ExternalArtistID
		}
	}
	return out, nil
}

// match finds the followed artists that (source, id) with this name can be.
// sure is false when only the name says so.
func (s *Service) match(ctx context.Context, source, id, name string) (rows []db.FollowedArtist, sure bool, err error) {
	if source != SourceLibrary {
		a, err := s.q.GetFollowedArtistByExternal(ctx, db.GetFollowedArtistByExternalParams{Source: source, ExternalID: id})
		if err == nil {
			return []db.FollowedArtist{a}, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}
	key := artistKey(name)
	if key == "" {
		return nil, false, nil
	}
	byKey, err := s.q.ListFollowedArtistsByKey(ctx, key)
	if err != nil || len(byKey) == 0 {
		return nil, false, err
	}
	want := map[string]string{source: id}
	if source == SourceLibrary {
		if want, err = s.libraryLinks(ctx, id, key); err != nil {
			return nil, false, err
		}
	}
	for _, a := range byKey {
		links, err := s.q.ListFollowedArtistSources(ctx, []string{a.ID})
		if err != nil {
			return nil, false, err
		}
		if !conflicts(links, want) {
			rows = append(rows, a)
		}
	}
	return rows, false, nil
}

// conflicts reports whether the links say it is somebody else: another id on a
// source, or a source that was asked and doesn't have the artist.
func conflicts(links []db.FollowedArtistSource, want map[string]string) bool {
	for _, l := range links {
		w := want[l.Source]
		if w == "" || w == l.ExternalID {
			continue
		}
		if l.ExternalID != "" || (l.NextCheckAt > 0 && l.Failures == 0) {
			return true
		}
	}
	return false
}

// Follow makes userID follow an artist. Following twice is fine.
func (s *Service) Follow(ctx context.Context, userID, source, id string) (Artist, error) {
	name, cover, err := s.profile(ctx, source, id)
	if err != nil {
		return Artist{}, err
	}
	if strings.TrimSpace(name) == "" {
		return Artist{}, upstream(errors.New("the artist has no name"))
	}
	titles, err := s.titlesToCompare(ctx, source, id, name)
	if err != nil {
		return Artist{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.findOrCreate(ctx, source, id, name, cover, titles)
	if err != nil {
		return Artist{}, err
	}
	now := s.now().Unix()
	if err := s.q.InsertArtistFollow(ctx, db.InsertArtistFollowParams{UserID: userID, ArtistID: a.ID, CreatedAt: now}); err != nil {
		return Artist{}, err
	}
	if err := s.q.RecheckFollowedArtist(ctx, db.RecheckFollowedArtistParams{ArtistID: a.ID, CheckedAt: now - freshCheck}); err != nil {
		return Artist{}, err
	}
	s.Kick()
	f, err := s.q.GetArtistFollow(ctx, db.GetArtistFollowParams{UserID: userID, ArtistID: a.ID})
	if err != nil {
		return Artist{}, err
	}
	out, err := s.view(ctx, []db.ListArtistFollowsRow{{ID: a.ID, ArtistKey: a.ArtistKey, Name: a.Name, CoverUrl: a.CoverUrl, FollowedAt: f.CreatedAt}})
	if err != nil {
		return Artist{}, err
	}
	return out[0], nil
}

// titlesToCompare fetches an external artist's release titles when a followed
// artist has the same name but isn't known to be the same person, so findOrCreate
// can tell. Nil when there is nothing to compare or the source can't say.
func (s *Service) titlesToCompare(ctx context.Context, source, id, name string) (map[string]bool, error) {
	if source == SourceLibrary {
		return nil, nil
	}
	rows, sure, err := s.match(ctx, source, id, name)
	if err != nil || sure || len(rows) == 0 {
		return nil, err
	}
	src, err := s.source(source)
	if err != nil {
		return nil, err
	}
	albums, err := src.GetArtistDiscography(ctx, id)
	if err != nil {
		return nil, nil // go by the name
	}
	return titleSet(albums), nil
}

func titleSet(albums []core.ExternalAlbum) map[string]bool {
	out := map[string]bool{}
	for _, al := range albums {
		out[coverage.TitleKey(al.Name)] = true
	}
	return out
}

func (s *Service) findOrCreate(ctx context.Context, source, id, name, cover string, titles map[string]bool) (db.FollowedArtist, error) {
	rows, sure, err := s.match(ctx, source, id, name)
	if err != nil {
		return db.FollowedArtist{}, err
	}
	links := map[string]string{}
	if source == SourceLibrary {
		if links, err = s.libraryLinks(ctx, id, artistKey(name)); err != nil {
			return db.FollowedArtist{}, err
		}
	} else {
		links[source] = id
	}
	for _, a := range rows {
		if !sure && source != SourceLibrary {
			same, err := s.shareReleases(ctx, a.ID, titles)
			if err != nil {
				return db.FollowedArtist{}, err
			}
			if !same {
				continue
			}
			if err := s.q.SetFollowedArtistExternal(ctx, db.SetFollowedArtistExternalParams{ArtistID: a.ID, Source: source, ExternalID: id}); err != nil {
				return db.FollowedArtist{}, err
			}
		}
		if a.CoverUrl == "" && cover != "" {
			a.CoverUrl = cover
			if err := s.q.SetFollowedArtistCover(ctx, db.SetFollowedArtistCoverParams{CoverUrl: cover, ID: a.ID}); err != nil {
				return db.FollowedArtist{}, err
			}
		}
		return a, nil
	}

	a := db.FollowedArtist{ID: uuid.NewString(), ArtistKey: artistKey(name), Name: name, CoverUrl: cover, CreatedAt: s.now().Unix()}
	tx, err := s.sqldb.BeginTx(ctx, nil)
	if err != nil {
		return a, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.InsertFollowedArtist(ctx, db.InsertFollowedArtistParams(a)); err != nil {
		return a, err
	}
	for src, ext := range links {
		if _, err := q.GetFollowedArtistByExternal(ctx, db.GetFollowedArtistByExternalParams{Source: src, ExternalID: ext}); err == nil {
			continue // that is somebody else's
		} else if !errors.Is(err, sql.ErrNoRows) {
			return a, err
		}
		if err := q.SetFollowedArtistExternal(ctx, db.SetFollowedArtistExternalParams{ArtistID: a.ID, Source: src, ExternalID: ext}); err != nil {
			return a, err
		}
	}
	return a, tx.Commit()
}

// shareReleases reports whether an artist's known releases include one of the
// titles. With nothing to compare on either side the name has to do.
func (s *Service) shareReleases(ctx context.Context, artistID string, titles map[string]bool) (bool, error) {
	if len(titles) == 0 {
		return true, nil
	}
	rels, err := s.q.ListArtistReleases(ctx, artistID)
	if err != nil {
		return false, err
	}
	for _, r := range rels {
		if titles[r.TitleKey] {
			return true, nil
		}
	}
	return len(rels) == 0, nil
}

// Unfollow stops userID following a followed artist. Not following is fine.
func (s *Service) Unfollow(ctx context.Context, userID, artistID string) error {
	return s.q.DeleteArtistFollow(ctx, db.DeleteArtistFollowParams{UserID: userID, ArtistID: artistID})
}

// Status says whether userID follows the artist (source, id). name may be
// empty; with it, an artist followed under another source is recognised too.
func (s *Service) Status(ctx context.Context, userID, source, id, name string) (Status, error) {
	if source == SourceLibrary && name == "" {
		var err error
		if name, _, err = s.profile(ctx, source, id); err != nil {
			return Status{}, err
		}
	}
	rows, _, err := s.match(ctx, source, id, name)
	if err != nil {
		return Status{}, err
	}
	for _, a := range rows {
		_, err := s.q.GetArtistFollow(ctx, db.GetArtistFollowParams{UserID: userID, ArtistID: a.ID})
		if err == nil {
			return Status{Following: true, ID: a.ID}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Status{}, err
		}
	}
	return Status{}, nil
}

// List returns a page of the artists userID follows, by name, and how many
// there are. q keeps the names that contain it.
func (s *Service) List(ctx context.Context, userID, q string, limit, offset int) ([]Artist, int, error) {
	q = matching.Normalize(q)
	n, err := s.q.CountArtistFollows(ctx, db.CountArtistFollowsParams{UserID: userID, Q: q})
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.q.ListArtistFollows(ctx, db.ListArtistFollowsParams{UserID: userID, Q: q, Max: int64(limit), Skip: int64(offset)})
	if err != nil {
		return nil, 0, err
	}
	out, err := s.view(ctx, rows)
	return out, int(n), err
}

// view fills in where each artist can be opened.
func (s *Service) view(ctx context.Context, rows []db.ListArtistFollowsRow) ([]Artist, error) {
	out := make([]Artist, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids, keys := make([]string, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		ids[i], keys[i] = r.ID, r.ArtistKey
	}
	linkRows, err := s.q.ListFollowedArtistSources(ctx, ids)
	if err != nil {
		return nil, err
	}
	links := map[string][]db.FollowedArtistSource{}
	for _, l := range linkRows {
		links[l.ArtistID] = append(links[l.ArtistID], l)
	}
	libRows, err := s.q.ListLibraryArtistsByKeys(ctx, keys)
	if err != nil {
		return nil, err
	}
	lib := map[string]db.ListLibraryArtistsByKeysRow{}
	for _, l := range libRows {
		lib[l.ArtistKey] = l
	}
	extRows, err := s.q.ListArtistExternalsByKeys(ctx, keys)
	if err != nil {
		return nil, err
	}
	libLinks := map[string]map[string]string{}
	for _, e := range extRows {
		if libLinks[e.ArtistKey] == nil {
			libLinks[e.ArtistKey] = map[string]string{}
		}
		libLinks[e.ArtistKey][e.Source] = e.ExternalID
	}
	live := s.sources()
	for _, r := range rows {
		a := Artist{ID: r.ID, Name: r.Name, CoverURL: r.CoverUrl, FollowedAt: r.FollowedAt}
		if l, ok := lib[r.ArtistKey]; ok && !conflicts(links[r.ID], libLinks[r.ArtistKey]) {
			a.Source, a.ExternalID, a.CoverArtID = SourceLibrary, l.ArtistID, l.CoverArtID
		} else {
			for _, src := range live {
				for _, k := range links[r.ID] {
					if a.Source == "" && k.Source == src.Name() && k.ExternalID != "" {
						a.Source, a.ExternalID = k.Source, k.ExternalID
					}
				}
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// Prefs returns userID's settings; notifications are on until switched off.
func (s *Service) Prefs(ctx context.Context, userID string) (Prefs, error) {
	p, err := s.q.GetFollowPrefs(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return Prefs{Notify: true}, nil
	}
	return Prefs{Notify: p.Notify != 0}, err
}

// SetPrefs saves userID's settings. Switching notifications off also drops
// the ones still waiting to go out.
func (s *Service) SetPrefs(ctx context.Context, userID string, p Prefs) error {
	on := int64(0)
	if p.Notify {
		on = 1
	}
	if err := s.q.UpsertFollowPrefs(ctx, db.UpsertFollowPrefsParams{UserID: userID, Notify: on, UpdatedAt: s.now().Unix()}); err != nil {
		return err
	}
	if p.Notify {
		return nil
	}
	return s.q.DeleteWaitingReleaseAlerts(ctx, userID)
}

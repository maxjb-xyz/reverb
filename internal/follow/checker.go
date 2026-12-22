package follow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/coverage"
	"github.com/maxjb-xyz/reverb/internal/notification"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// How the check works
//
// Each source is asked about each followed artist about once a day. A source's
// first answer for an artist only records what is out already. After that, a
// release nobody has seen for the artist is new when its date is recent. A
// release dated in the future is kept as upcoming and becomes news on a check
// after its date. What a check found is saved in one transaction together with
// the time of the next check, so stopping halfway loses nothing and repeats
// nothing.
//
// A user is told about a release only when the source was checked since they
// followed the artist (or the release came out after they did), so following
// never brings up the back catalogue. Alerts wait in release_alerts and go out
// at the end of a run, one notification per user for all of them.

const (
	stateSeen     = "seen"
	stateUpcoming = "upcoming"
	stateUndated  = "undated"

	callTimeout   = time.Minute
	backoffBase   = 15 * time.Minute
	outageMax     = 6 * time.Hour
	noMatchRetry  = 7 * 24 * time.Hour // look again for an artist a source doesn't have
	notYetRetry   = time.Hour
	keepUnused    = 90 * 24 * time.Hour // forget an artist nobody follows after this
	maxDetails    = 5                   // track counts looked up per check
	maxInMessage  = 20                  // releases listed in one notification
	maxCandidates = 3                   // artists of one name compared on a source

	// freshCheck is in seconds: a check this short before a follow counts as
	// the follow's first check.
	freshCheck = 3600
)

// outage counts a source's failures in a row and pauses it when it looks down.
type outage struct {
	failures int
	until    time.Time
}

// errNotYet: the source can't be matched until another one has answered.
var errNotYet = errors.New("follow: nothing to compare the artist with yet")

func backoff(n int, most time.Duration) time.Duration {
	d := backoffBase
	for i := 1; i < n && d < most; i++ {
		d *= 2
	}
	return min(d, most)
}

// Start checks in the background: after initialDelay, on every tick, and soon
// after somebody follows an artist or the sources change.
func (s *Service) Start(ctx context.Context, initialDelay, tick time.Duration) {
	go func() {
		if s.sleep(ctx, initialDelay) != nil {
			return
		}
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			if err := s.Run(ctx); err != nil && ctx.Err() == nil {
				log.Printf("follow: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-s.kick:
			}
		}
	}()
}

// Run checks the artists that are due, then sends the notifications.
func (s *Service) Run(ctx context.Context) error {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.changed.Swap(false) {
		clear(s.down)
		if err := s.q.RetryFailedArtistSources(ctx); err != nil {
			return err
		}
	}
	for _, src := range s.sources() {
		if err := s.checkSource(ctx, src); err != nil {
			return err
		}
	}
	if err := s.sendAlerts(ctx); err != nil {
		return err
	}
	s.mu.Lock() // not while somebody is following one of them
	defer s.mu.Unlock()
	return s.q.DeleteUnfollowedArtists(ctx, s.now().Add(-keepUnused).Unix())
}

func (s *Service) checkSource(ctx context.Context, src Source) error {
	name := src.Name()
	if o := s.down[name]; o != nil && s.now().Before(o.until) {
		return nil
	}
	artists, err := s.q.ListArtistsDueForReleases(ctx, db.ListArtistsDueForReleasesParams{
		Source: name, Now: s.now().Unix(), Max: int64(s.opt.Batch),
	})
	if err != nil {
		return err
	}
	for _, a := range artists {
		link, err := s.q.GetFollowedArtistSource(ctx, db.GetFollowedArtistSourceParams{ArtistID: a.ID, Source: name})
		if errors.Is(err, sql.ErrNoRows) {
			link = db.FollowedArtistSource{ArtistID: a.ID, Source: name}
		} else if err != nil {
			return err
		}
		err = s.checkArtist(ctx, src, a, link)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var down sourceError
		switch {
		case err == nil:
			delete(s.down, name)
		case errors.As(err, &down):
			log.Printf("follow: %s: releases of %q: %v", name, a.Name, err)
			link.Failures++
			link.NextCheckAt = s.now().Add(s.spread(backoff(int(link.Failures), s.opt.Interval))).Unix()
			if _, err := s.saveLink(ctx, s.q, link); err != nil {
				return err
			}
			o := s.down[name]
			if o == nil {
				o = &outage{}
				s.down[name] = o
			}
			o.failures++
			if o.failures >= 3 {
				o.until = s.now().Add(backoff(o.failures-2, outageMax))
				log.Printf("follow: %s keeps failing, trying again after %s", name, o.until.Format(time.TimeOnly))
				return nil
			}
		default:
			return fmt.Errorf("save releases of %q: %w", a.Name, err)
		}
	}
	return nil
}

// sourceError is a failed call to a source, as opposed to our own database.
type sourceError struct{ error }

func (e sourceError) Unwrap() error { return e.error }

// spread moves a delay by up to 10% either way, so artists followed together
// drift apart.
func (s *Service) spread(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.9 + 0.2*s.jitter()))
}

// saveLink reports false when the link was changed meanwhile, so what was found
// out is about somebody else. The artist is due again then.
func (s *Service) saveLink(ctx context.Context, q *db.Queries, l db.FollowedArtistSource) (bool, error) {
	n, err := q.UpsertFollowedArtistSource(ctx, db.UpsertFollowedArtistSourceParams(l))
	return n > 0, err
}

// call paces one request to a source and gives it a time limit.
func call[T any](ctx context.Context, s *Service, f func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := s.sleep(ctx, s.opt.Pace); err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	v, err := f(ctx)
	if err != nil {
		return zero, sourceError{err}
	}
	return v, nil
}

func (s *Service) checkArtist(ctx context.Context, src Source, a db.FollowedArtist, link db.FollowedArtistSource) error {
	began := s.now()
	var albums []core.ExternalAlbum
	if link.ExternalID == "" {
		ext, found, err := s.resolve(ctx, src, a)
		wait := noMatchRetry
		if errors.Is(err, errNotYet) {
			wait, err = notYetRetry, nil
		}
		if err != nil {
			return err
		}
		if ext == "" {
			link.Failures = 0
			if wait == notYetRetry {
				link.Failures = 1 // not looked up yet, as opposed to not there
			}
			link.NextCheckAt = began.Add(s.spread(wait)).Unix()
			_, err := s.saveLink(ctx, s.q, link)
			return err
		}
		link.ExternalID, albums = ext, found
	}
	if albums == nil {
		var err error
		albums, err = call(ctx, s, func(ctx context.Context) ([]core.ExternalAlbum, error) {
			return src.GetArtistDiscography(ctx, link.ExternalID)
		})
		if err != nil {
			return err
		}
	}
	rels := collapse(src.Name(), albums)
	if err := s.fillTrackCounts(ctx, src, a.ID, rels); err != nil {
		return err
	}

	checkedBefore := link.CheckedAt
	// An empty first answer is no record of what is out: the next one with
	// releases in it is the first.
	if len(rels) > 0 || checkedBefore > 0 {
		link.CheckedAt = began.Unix()
	}
	link.Failures = 0
	link.NextCheckAt = began.Add(s.spread(s.opt.Interval)).Unix()

	tx, err := s.sqldb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	// The write comes first: it takes the lock the rest of the reads rely on.
	if ok, err := s.saveLink(ctx, q, link); err != nil || !ok {
		return err
	}
	if err := s.record(ctx, q, a.ID, rels, checkedBefore, began); err != nil {
		return err
	}
	// The artist page reads this cache, which is otherwise never refreshed.
	if len(albums) > 0 {
		b, err := json.Marshal(albums)
		if err != nil {
			return err
		}
		if err := q.UpsertDiscographyCache(ctx, db.UpsertDiscographyCacheParams{
			Source: src.Name(), ExternalArtistID: link.ExternalID, AlbumsJson: string(b), FetchedAt: began.Unix(),
		}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// resolve finds who an artist is on a source. Several artists can share a
// name, so when releases are known the candidates' releases are compared. It
// returns the releases too when it fetched them.
func (s *Service) resolve(ctx context.Context, src Source, a db.FollowedArtist) (string, []core.ExternalAlbum, error) {
	links, err := s.q.ListFollowedArtistSources(ctx, []string{a.ID})
	if err != nil {
		return "", nil, err
	}
	linked := false
	for _, l := range links {
		linked = linked || l.ExternalID != ""
	}
	known := map[string]bool{}
	rels, err := s.q.ListArtistReleases(ctx, a.ID)
	if err != nil {
		return "", nil, err
	}
	for _, r := range rels {
		known[r.TitleKey] = true
	}
	if linked && len(known) == 0 {
		return "", nil, errNotYet
	}
	if !linked {
		tracks, err := s.q.ListLibraryTracksByArtistKeys(ctx, []string{a.ArtistKey})
		if err != nil {
			return "", nil, err
		}
		for _, t := range tracks {
			if t.Album != "" {
				known[coverage.TitleKey(t.Album)] = true
			}
		}
	}

	hits, err := call(ctx, s, func(ctx context.Context) ([]core.ExternalResult, error) {
		return src.Search(ctx, a.Name, core.EntityArtist)
	})
	if err != nil {
		return "", nil, err
	}
	var ids []string
	for _, h := range hits {
		if artistKey(h.Title) != a.ArtistKey || h.ExternalID == "" {
			continue
		}
		_, err := s.q.GetFollowedArtistByExternal(ctx, db.GetFollowedArtistByExternalParams{Source: src.Name(), ExternalID: h.ExternalID})
		if err == nil {
			continue // followed separately, so somebody else
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", nil, err
		}
		if ids = append(ids, h.ExternalID); len(ids) == maxCandidates {
			break
		}
	}
	if len(ids) == 0 {
		return "", nil, nil
	}
	if len(known) == 0 {
		return ids[0], nil, nil
	}
	best, bestShared := "", 0
	var bestAlbums []core.ExternalAlbum
	for _, id := range ids {
		albums, err := call(ctx, s, func(ctx context.Context) ([]core.ExternalAlbum, error) { return src.GetArtistDiscography(ctx, id) })
		if err != nil {
			return "", nil, err
		}
		shared := 0
		for t := range titleSet(albums) {
			if known[t] {
				shared++
			}
		}
		if shared > bestShared {
			best, bestShared, bestAlbums = id, shared, albums
		}
	}
	if best == "" && !linked {
		return ids[0], nil, nil // only the library to go by, and it may hold bootlegs
	}
	return best, bestAlbums, nil
}

// collapse turns a source's releases into one row per release, whatever its
// editions. A release is as old as its oldest edition.
func collapse(source string, albums []core.ExternalAlbum) []db.ArtistRelease {
	type id struct{ kind, title string }
	oldest := map[id]string{}
	in := make([]core.ExternalAlbum, len(albums))
	for i, al := range albums {
		if al.Kind != "single" {
			al.Kind = "album"
		}
		in[i] = al
		k := id{al.Kind, coverage.TitleKey(al.Name)}
		if d := al.ReleaseDate; d != "" && (oldest[k] == "" || d < oldest[k]) {
			oldest[k] = d
		}
	}
	out := []db.ArtistRelease{}
	for _, al := range coverage.Canonicalize(in) {
		k := id{al.Kind, coverage.TitleKey(al.Name)}
		if al.ExternalID == "" || k.title == "" {
			continue
		}
		out = append(out, db.ArtistRelease{
			Source: source, Kind: k.kind, TitleKey: k.title, ExternalID: al.ExternalID, Name: al.Name,
			CoverUrl: al.CoverURL, ReleaseDate: oldest[k], TotalTracks: int64(al.TotalTracks),
		})
	}
	return out
}

// fillTrackCounts looks up how many tracks recent releases have when the
// source's list doesn't say, for the owned/missing state. It does without when
// the source refuses.
func (s *Service) fillTrackCounts(ctx context.Context, src Source, artistID string, rels []db.ArtistRelease) error {
	stored, err := s.q.ListArtistReleases(ctx, artistID)
	if err != nil {
		return err
	}
	counts := map[string]int64{}
	for _, r := range stored {
		if r.Source == src.Name() {
			counts[r.ExternalID] = r.TotalTracks
		}
	}
	now := s.now().UTC()
	since, today := now.Add(-s.opt.FeedWindow).Format(time.DateOnly), now.Format(time.DateOnly)
	left := maxDetails
	for i := range rels {
		r := &rels[i]
		if r.TotalTracks == 0 {
			r.TotalTracks = counts[r.ExternalID]
		}
		if r.TotalTracks > 0 || left == 0 || r.ReleaseDate < since || r.ReleaseDate > today {
			continue
		}
		left--
		al, err := call(ctx, s, func(ctx context.Context) (core.ExternalAlbum, error) { return src.GetAlbum(ctx, r.ExternalID) })
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		r.TotalTracks = int64(max(al.TotalTracks, len(al.Tracks)))
	}
	return nil
}

type age int

const (
	ageUnknown age = iota
	ageOld
	ageRecent
	ageFuture
)

// ageOf places a release date. today and cutoff are YYYY-MM-DD. A month counts
// as recent when any day in it is; a bare year says too little unless it is
// clearly past or future.
func ageOf(date, today, cutoff string) age {
	n := len(date)
	switch {
	case n != 4 && n != 7 && n != 10:
		return ageUnknown
	case date > today[:n]:
		return ageFuture
	case date < cutoff[:n]:
		return ageOld
	case n == 4:
		return ageUnknown
	default:
		return ageRecent
	}
}

// record saves a source's releases of an artist and queues alerts for the new
// ones. checkedBefore is when the source was last checked (0: never).
func (s *Service) record(ctx context.Context, q *db.Queries, artistID string, rels []db.ArtistRelease, checkedBefore int64, at time.Time) error {
	stored, err := q.ListArtistReleases(ctx, artistID)
	if err != nil {
		return err
	}
	followers, err := q.ListReleaseFollowers(ctx, artistID)
	if err != nil {
		return err
	}
	first := checkedBefore == 0
	since := at
	if !first {
		since = time.Unix(checkedBefore, 0)
	}
	// After an outage, what came out meanwhile is still news.
	cut := since.Add(-s.opt.Recent)
	if oldest := at.Add(-s.opt.RecentMax); cut.Before(oldest) {
		cut = oldest
	}
	today, cutoff := at.UTC().Format(time.DateOnly), cut.UTC().Format(time.DateOnly)

	both := listsBoth(rels) // no artist id on these yet
	for _, r := range rels {
		apart := both[releaseTitle{"", r.Source, r.TitleKey}]
		r.ArtistID, r.FirstSeenAt = artistID, at.Unix()
		own := -1
		knownElsewhere := false
		for i, o := range stored {
			switch {
			case o.Source == r.Source && o.Kind == r.Kind && o.TitleKey == r.TitleKey:
				own = i
			case o.State == stateSeen && sameRelease(o, r) && (o.Kind == r.Kind || !apart):
				knownElsewhere = true
			}
		}
		before := ""
		if own >= 0 {
			before = stored[own].State
			r.FirstSeenAt = stored[own].FirstSeenAt
			if r.TotalTracks == 0 {
				r.TotalTracks = stored[own].TotalTracks
			}
		}
		news := false
		r.State = stateSeen
		if before != stateSeen {
			switch ageOf(r.ReleaseDate, today, cutoff) {
			case ageFuture:
				r.State = stateUpcoming
			case ageUnknown:
				if !first {
					r.State = stateUndated
				}
			case ageRecent:
				news = !knownElsewhere && (!first || before == stateUpcoming)
			}
		}
		if own < 0 || stored[own] != r {
			if err := q.UpsertArtistRelease(ctx, db.UpsertArtistReleaseParams(r)); err != nil {
				return err
			}
		}
		if own >= 0 {
			stored[own] = r
		} else {
			stored = append(stored, r)
		}
		if !news {
			continue
		}
		for _, f := range followers {
			told := checkedBefore >= f.CreatedAt-freshCheck
			if before == stateUpcoming && time.Unix(f.CreatedAt, 0).UTC().Format(time.DateOnly) < r.ReleaseDate {
				told = true
			}
			if !told {
				continue
			}
			if err := q.InsertReleaseAlert(ctx, db.InsertReleaseAlertParams{
				UserID: f.UserID, ArtistID: artistID, Kind: r.Kind, TitleKey: r.TitleKey, Source: r.Source, CreatedAt: at.Unix(),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// sendAlerts turns waiting alerts into one notification per user. A user hears
// from it at most every NotifyGap; until then alerts gather.
func (s *Service) sendAlerts(ctx context.Context) error {
	users, err := s.q.ListUsersWithWaitingAlerts(ctx)
	if err != nil {
		return err
	}
	for _, u := range users {
		last, err := s.q.LastReleaseAlertTime(ctx, u)
		if err != nil {
			return err
		}
		if last > 0 && s.now().Sub(time.Unix(last, 0)) < s.opt.NotifyGap {
			continue
		}
		if err := s.notify(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) notify(ctx context.Context, userID string) error {
	tx, err := s.sqldb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	// Take the write lock before reading, as in checkArtist.
	if err := q.DeleteOrphanReleaseAlerts(ctx, userID); err != nil {
		return err
	}
	rows, err := q.ListWaitingReleaseAlerts(ctx, userID)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return tx.Commit()
	}
	n, err := notification.NewService(q, s.now).Create(ctx, message(userID, rows))
	if err != nil {
		return err
	}
	if err := q.MarkReleaseAlertsNotified(ctx, db.MarkReleaseAlertsNotifiedParams{NotifiedAt: s.now().Unix(), UserID: userID}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.bus != nil {
		s.bus.Publish(notification.NewEvent(n))
	}
	return nil
}

func message(userID string, rows []db.ListWaitingReleaseAlertsRow) core.Notification {
	data := &core.NotificationData{ReleaseCount: len(rows)}
	artists := map[string]bool{}
	for i, r := range rows {
		artists[r.ArtistID] = true
		if i < maxInMessage {
			data.Releases = append(data.Releases, core.NotificationRelease{
				Source: r.Source, ExternalID: r.ExternalID, Name: r.Name, Artist: r.ArtistName,
				CoverURL: r.CoverUrl, Kind: r.Kind, ReleaseDate: r.ReleaseDate,
			})
		}
	}
	n := core.Notification{UserID: userID, Type: core.NotifyNewRelease, Data: data}
	switch {
	case len(rows) == 1:
		n.Title = "New release from " + rows[0].ArtistName
		n.Body = rows[0].Name
	case len(artists) == 1:
		n.Title = fmt.Sprintf("%d new releases from %s", len(rows), rows[0].ArtistName)
		n.Body = listNames(rows, func(r db.ListWaitingReleaseAlertsRow) string { return r.Name })
	default:
		n.Title = fmt.Sprintf("%d new releases from artists you follow", len(rows))
		n.Body = listNames(rows, func(r db.ListWaitingReleaseAlertsRow) string { return r.Name + " by " + r.ArtistName })
	}
	return n
}

// listNames names the first three releases and counts the rest.
func listNames(rows []db.ListWaitingReleaseAlertsRow, name func(db.ListWaitingReleaseAlertsRow) string) string {
	const most = 3
	parts := []string{}
	for _, r := range rows[:min(len(rows), most)] {
		parts = append(parts, name(r))
	}
	out := strings.Join(parts, ", ")
	if rest := len(rows) - most; rest > 0 {
		out += fmt.Sprintf(" and %d more", rest)
	}
	return out
}

package libindex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/library"
)

func (e *env) changes(t *testing.T, since string, limit int) Changes {
	t.Helper()
	c, err := e.svc.Changes(context.Background(), since, limit)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (e *env) set(tracks ...library.IndexedTrack) { e.lib.batches = [][]library.IndexedTrack{tracks} }

func syncIDs(c Changes) []string {
	out := []string{}
	for _, t := range c.Tracks {
		out = append(out, t.ID)
	}
	return out
}

// replica is a client: it applies pages the way the API tells clients to.
type replica struct {
	tracks map[string]SyncTrack
	cursor string
	resets int
}

func (r *replica) apply(c Changes) {
	if c.Reset || r.tracks == nil {
		r.tracks = map[string]SyncTrack{}
	}
	if c.Reset {
		r.resets++
	}
	for _, t := range c.Tracks {
		r.tracks[t.ID] = t
	}
	for _, id := range c.Deleted {
		delete(r.tracks, id)
	}
	r.cursor = c.Cursor
}

func (r *replica) sync(t *testing.T, e *env, limit int) (pages int) {
	t.Helper()
	for {
		c := e.changes(t, r.cursor, limit)
		if len(c.Tracks)+len(c.Deleted) > limit {
			t.Fatalf("page holds %d+%d rows, limit %d", len(c.Tracks), len(c.Deleted), limit)
		}
		r.apply(c)
		if pages++; !c.HasMore {
			return pages
		}
		if pages > 1000 {
			t.Fatal("sync never ends")
		}
	}
}

func (r *replica) titles() map[string]string {
	out := map[string]string{}
	for id, t := range r.tracks {
		out[id] = t.Title
	}
	return out
}

func f64(v float64) *float64 { return &v }

func TestChanges_FullSyncCarriesWhatAClientNeeds(t *testing.T) {
	e := newEnv(t)
	tk := song("t1", "Halo", "Beyoncé", "Fierce")
	tk.CoverArtID, tk.Suffix, tk.ContentType, tk.AddedAt = "mf-1", "flac", "audio/flac", 1_700_000_000
	tk.Genres = []string{"R&B", "Pop"}
	tk.AlbumArtist, tk.AlbumArtistID = "Beyoncé", "ar:Beyoncé"
	tk.ReplayGain = &core.ReplayGain{TrackGain: f64(-7.5), TrackPeak: f64(0.98)}
	e.set(tk, song("t2", "Plain", "X", "Y"))
	e.run(t)
	c := e.changes(t, "", 0)
	if c.HasMore || c.Reset || c.Cursor == "" || len(c.Deleted) != 0 || !slices.Equal(syncIDs(c), []string{"t1", "t2"}) {
		t.Fatalf("changes = %+v", c)
	}
	raw, _ := json.Marshal(c)
	var body struct {
		Tracks  []map[string]any `json:"tracks"`
		Deleted []string         `json:"deleted"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		"id": "t1", "title": "Halo", "albumId": "al:Fierce", "artistId": "ar:Beyoncé", "coverArtId": "mf-1", "year": 2001.0,
		"addedAt": 1_700_000_000.0, "durationMs": 200_000.0, "suffix": "flac", "contentType": "audio/flac", "albumArtistId": "ar:Beyoncé",
	} {
		if body.Tracks[0][k] != want {
			t.Errorf("%s = %v, want %v", k, body.Tracks[0][k], want)
		}
	}
	if g := fmt.Sprint(body.Tracks[0]["genres"]); g != "[R&B Pop]" {
		t.Errorf("genres = %s", g)
	}
	if rg := fmt.Sprint(body.Tracks[0]["replayGain"]); rg != "map[trackGain:-7.5 trackPeak:0.98]" {
		t.Errorf("replayGain = %s", rg)
	}
	if _, set := body.Tracks[1]["replayGain"]; set {
		t.Error("unknown replayGain must be left out")
	}
	if body.Tracks[1]["genres"] == nil || body.Deleted == nil {
		t.Error("lists must be [] and not null")
	}
}

func TestChanges_UnchangedRebuildIsSilent(t *testing.T) {
	e := newEnv(t)
	a := song("t1", "a", "X", "A")
	a.Genres = []string{"Rock", "Indie"}
	a.ReplayGain = &core.ReplayGain{AlbumGain: f64(-3.21)}
	e.set(a, song("t2", "b", "X", "A"))
	e.run(t)
	cur := e.changes(t, "", 0).Cursor
	a.Genres = []string{"Indie", "Rock"} // the same tags, listed differently
	e.set(song("t2", "b", "X", "A"), a)
	e.run(t)
	if c := e.changes(t, cur, 0); len(c.Tracks)+len(c.Deleted) != 0 || c.HasMore || c.Reset || c.Cursor != cur {
		t.Fatalf("changes after a no-op rebuild = %+v", c)
	}
}

func TestChanges_ReportsEditsAdditionsAndDeletions(t *testing.T) {
	e := newEnv(t)
	e.set(song("t1", "a", "X", "A"), song("t2", "b", "X", "A"), song("t3", "c", "X", "A"))
	e.run(t)
	cur := e.changes(t, "", 0).Cursor
	b := song("t2", "b", "X", "A")
	b.ReplayGain = &core.ReplayGain{TrackGain: f64(0)} // 0 dB is a value, not "unknown"
	e.set(song("t1", "a", "X", "A"), b, song("t4", "d", "X", "A"))
	e.run(t)
	c := e.changes(t, cur, 0)
	if !slices.Equal(syncIDs(c), []string{"t2", "t4"}) || !slices.Equal(c.Deleted, []string{"t3"}) {
		t.Fatalf("changes = %v deleted %v", syncIDs(c), c.Deleted)
	}
	if rg := c.Tracks[0].ReplayGain; rg == nil || rg.TrackGain == nil || *rg.TrackGain != 0 {
		t.Fatalf("replayGain = %+v", rg)
	}
	// It comes back: no longer deleted.
	e.set(song("t1", "a", "X", "A"), b, song("t3", "c", "X", "A"), song("t4", "d", "X", "A"))
	e.run(t)
	if c := e.changes(t, cur, 0); len(c.Deleted) != 0 || !slices.Contains(syncIDs(c), "t3") {
		t.Fatalf("changes = %v deleted %v", syncIDs(c), c.Deleted)
	}
}

func TestChanges_FailedPartialAndTruncatedWalksDeleteNothing(t *testing.T) {
	e := newEnv(t)
	full := []library.IndexedTrack{song("t1", "a", "X", "A"), song("t2", "b", "X", "A"), song("t3", "c", "X", "A")}
	e.set(full...)
	e.run(t)
	cur := e.changes(t, "", 0).Cursor
	check := func(what string) {
		t.Helper()
		if c := e.changes(t, cur, 0); len(c.Deleted) != 0 || c.Reset {
			t.Fatalf("%s: deleted %v reset %v", what, c.Deleted, c.Reset)
		}
		if st, _ := e.svc.Status(context.Background()); st.Tracks != 3 {
			t.Fatalf("%s: %d tracks left", what, st.Tracks)
		}
	}

	// Errors half way, having listed an edited track first.
	e.set(song("t1", "edited", "X", "A"))
	e.lib.err = errors.New("connection reset")
	if err := e.svc.Run(context.Background()); err == nil {
		t.Fatal("want the walk's error")
	}
	check("failed walk")
	if c := e.changes(t, cur, 0); !slices.Equal(syncIDs(c), []string{"t1"}) {
		t.Fatalf("the edit that was seen = %v", syncIDs(c))
	}

	// Ends early without an error, once: the second walk has the rest.
	e.lib.err = nil
	first := e.lib.walks + 1
	e.lib.onWalk = func(n int) {
		if e.set(full...); n == first {
			e.set(full[0])
		}
	}
	e.run(t)
	check("truncated walk")

	// Ends early, and the check fails or lists nothing.
	for _, second := range []error{errors.New("down"), nil} {
		first = e.lib.walks + 1
		e.lib.onWalk = func(n int) {
			if e.set(full[0]); n != first {
				e.set()
				e.lib.err = second
			}
		}
		if err := e.svc.Run(context.Background()); err == nil {
			t.Fatal("want an error when removals can't be confirmed")
		}
		check("unconfirmed removal")
		e.lib.err = nil
	}
}

func TestChanges_PagingWhileRebuildsCommit(t *testing.T) {
	e := newEnv(t)
	lib := map[string]library.IndexedTrack{}
	put := func(i int, title string) {
		id := fmt.Sprintf("t%03d", i)
		lib[id] = song(id, title, "X", "A")
	}
	reindex := func() {
		var list []library.IndexedTrack
		for _, v := range lib {
			list = append(list, v)
		}
		slices.SortFunc(list, func(a, b library.IndexedTrack) int { return len(a.ID) - len(b.ID) })
		e.set(list...)
		e.run(t)
	}
	for i := range 60 {
		put(i, "v1")
	}
	reindex()

	var r replica
	delivered := map[string]int{}
	for step := 0; ; step++ {
		c := e.changes(t, r.cursor, 7)
		for _, tk := range c.Tracks {
			delivered[tk.ID+tk.Title]++
		}
		r.apply(c)
		if !c.HasMore {
			break
		}
		if step < 6 { // the library moves under the client
			put(step, fmt.Sprintf("v2-%d", step))        // maybe already delivered
			put(59-step, fmt.Sprintf("v2-%d", 59-step))  // maybe not yet
			put(100+step, "new")                         // added
			delete(lib, fmt.Sprintf("t%03d", 20+step*2)) // removed
			reindex()
		}
	}
	want := map[string]string{}
	for id, tk := range lib {
		want[id] = tk.Title
	}
	if got := r.titles(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("client has\n%v\nlibrary has\n%v", got, want)
	}
	for k, n := range delivered {
		if n != 1 {
			t.Errorf("%s delivered %d times", k, n)
		}
	}
	if r.resets != 0 {
		t.Fatalf("%d resets", r.resets)
	}
}

func TestChanges_PrunedTombstones(t *testing.T) {
	e := newEnv(t)
	e.set(song("t1", "a", "X", "A"), song("t2", "b", "X", "A"), song("t3", "c", "X", "A"), song("t4", "d", "X", "A"))
	e.run(t)
	old := &replica{}
	old.sync(t, e, 2)

	e.set(song("t1", "a", "X", "A"), song("t3", "c", "X", "A"), song("t4", "d", "X", "A"))
	e.run(t)
	recent := &replica{}
	recent.sync(t, e, 2)

	e.now = e.now.Add(91 * 24 * time.Hour)
	e.run(t)
	if rows := e.changes(t, "", 0); len(rows.Tracks) != 3 {
		t.Fatalf("full sync = %+v", rows)
	}
	recent.sync(t, e, 2)
	if recent.resets != 0 {
		t.Fatal("a client that saw the deletion must not start over")
	}
	// The old client missed a deletion that is gone. It starts over, and the
	// new full sync, whose first pages lie before the pruned range, finishes.
	old.sync(t, e, 1)
	if old.resets != 1 || fmt.Sprint(old.titles()) != fmt.Sprint(recent.titles()) {
		t.Fatalf("resets = %d, tracks = %v", old.resets, old.titles())
	}
}

func TestChanges_AnotherBackendStartsOver(t *testing.T) {
	e := newEnv(t)
	backend := "builtin"
	e.svc.opt.Backend = func() string { return backend }
	e.set(song("t1", "a", "X", "A"), song("t2", "b", "X", "A"))
	e.run(t)
	r := &replica{}
	r.sync(t, e, 1)
	stale := r.cursor

	// Switched, and the new library doesn't answer: nothing is served, nothing lost.
	backend = "external:http://nd"
	e.set()
	e.lib.err = errors.New("refused")
	_ = e.svc.Run(context.Background())
	if _, err := e.svc.Changes(context.Background(), stale, 0); !errors.Is(err, ErrNotIndexed) {
		t.Fatalf("err = %v, want ErrNotIndexed", err)
	}
	if _, ok, _ := e.svc.Search(context.Background(), "a", nil, 0, 0); ok {
		t.Fatal("search answered with another library's ids")
	}
	if st, _ := e.svc.Status(context.Background()); st.Tracks != 2 {
		t.Fatalf("failed walk dropped rows: %d left", st.Tracks)
	}

	e.lib.err = nil
	e.set(song("n1", "a", "X", "A"), song("n2", "z", "X", "A"))
	e.run(t)
	c := e.changes(t, stale, 1)
	if !c.Reset || !c.HasMore || len(c.Tracks) != 1 {
		t.Fatalf("changes = %+v", c)
	}
	r.sync(t, e, 1)
	if r.resets != 1 || fmt.Sprint(r.titles()) != "map[n1:a n2:z]" {
		t.Fatalf("resets = %d tracks = %v", r.resets, r.titles())
	}
	if res := e.search(t, "b"); len(res.Tracks) != 0 {
		t.Fatalf("old library still searchable: %+v", res.Tracks)
	}
}

func TestRun_StopsWhenTheBackendIsSwappedMidWalk(t *testing.T) {
	e := newEnv(t)
	backend := "one"
	e.svc.opt.Backend = func() string { return backend }
	e.lib.batches = [][]library.IndexedTrack{{song("t1", "a", "X", "A")}}
	e.lib.onWalk = func(int) { backend = "two" }
	if err := e.svc.Run(context.Background()); !errors.Is(err, errLibraryChanged) {
		t.Fatalf("err = %v", err)
	}
	if st, _ := e.svc.Status(context.Background()); st.Tracks != 0 {
		t.Fatal("tracks of one library were filed under another")
	}
}

func TestChanges_Cursors(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Changes(context.Background(), "", 0); !errors.Is(err, ErrNotIndexed) {
		t.Fatalf("before the first index: %v", err)
	}
	e.set(song("t1", "a", "X", "A"))
	e.run(t)
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, bad := range []string{"x", "!!", "17", enc("1|g|x|0"), enc("1||0|0"), enc("1|g|-1|0"), enc("9|g|1|1"), enc("1|g|1")} {
		if _, err := e.svc.Changes(context.Background(), bad, 0); !errors.Is(err, ErrBadCursor) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	// A position this index hasn't reached: its database was restored.
	c, _ := parseCursor(e.changes(t, "", 0).Cursor)
	c.seq += 100
	if got := e.changes(t, c.String(), 0); !got.Reset || len(got.Tracks) != 1 {
		t.Fatalf("changes = %+v", got)
	}
}

func TestRun_FillsRowsFromBeforeTheUpgrade(t *testing.T) {
	e := newEnv(t)
	e.set(song("t1", "Halo", "X", "A"))
	e.run(t)
	// As migration 0030 leaves an existing index.
	for _, q := range []string{
		`UPDATE library_tracks SET doc_id = 0, changed_seq = 0, search_key = ''`,
		`UPDATE library_index_state SET generation = '', seq = 0, complete = 0, doc_version = 0`,
		`INSERT INTO library_tracks_fts(library_tracks_fts) VALUES ('delete-all')`, `DELETE FROM library_albums`, `DELETE FROM library_artists`,
	} {
		if _, err := e.svc.sqldb.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	e.run(t)
	if got := trackIDs(e.search(t, "halo")); len(got) != 1 {
		t.Fatalf("tracks = %v", got)
	}
	if c := e.changes(t, "", 0); len(c.Tracks) != 1 {
		t.Fatalf("changes = %+v", c)
	}
}

func TestRun_NewSearchFormatRewritesWithoutTellingClients(t *testing.T) {
	e := newEnv(t)
	e.set(song("t1", "Halo", "X", "A"))
	e.run(t)
	cur := e.changes(t, "", 0).Cursor
	for _, q := range []string{
		`UPDATE library_tracks SET search_key = 'old'`, `UPDATE library_index_state SET doc_version = 0`,
		`INSERT INTO library_tracks_fts(library_tracks_fts) VALUES ('delete-all')`,
	} {
		if _, err := e.svc.sqldb.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	e.run(t)
	if got := trackIDs(e.search(t, "halo")); len(got) != 1 {
		t.Fatalf("tracks = %v", got)
	}
	if c := e.changes(t, cur, 0); len(c.Tracks) != 0 {
		t.Fatalf("changes = %+v", c)
	}
}

func TestStale_UntilACompleteRunThatStartedAfterwards(t *testing.T) {
	e := newEnv(t)
	e.set(song("t1", "a", "X", "A"))
	e.svc.MarkStale()
	e.lib.err = errors.New("down")
	_ = e.svc.Run(context.Background())
	if !e.svc.Stale() {
		t.Fatal("a failed run can't have caught up")
	}
	e.lib.err = nil
	e.lib.onWalk = func(int) { e.svc.MarkStale() } // changes again during the walk
	e.run(t)
	if !e.svc.Stale() {
		t.Fatal("the walk may have missed the second change")
	}
	e.lib.onWalk = nil
	e.run(t)
	if e.svc.Stale() {
		t.Fatal("still stale after a clean run")
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func TestStart_PicksUpChangesAndScans(t *testing.T) {
	e := newEnv(t)
	e.svc.opt.ChangeDelay, e.svc.opt.PollEvery = 50*time.Millisecond, 20*time.Millisecond
	setLib := func(count int, tracks ...library.IndexedTrack) {
		e.lib.mu.Lock()
		defer e.lib.mu.Unlock()
		e.set(tracks...)
		e.lib.scan.Count = count
	}
	found := func(q string) func() bool {
		return func() bool {
			r, ok, err := e.svc.Search(context.Background(), q, nil, 0, 0)
			return ok && err == nil && len(r.Tracks) == 1
		}
	}
	setLib(1, song("t1", "first", "X", "A"))
	ctx, cancel := context.WithCancel(context.Background())
	changed := make(chan struct{})
	e.svc.Start(ctx, changed, time.Hour, time.Hour)
	// Leave no run behind when the database closes.
	t.Cleanup(func() { cancel(); time.Sleep(100 * time.Millisecond) })

	waitFor(t, "a scanned library is indexed", found("first"))
	setLib(2, song("t1", "first", "X", "A"), song("t2", "second", "X", "A"))
	waitFor(t, "a scan by someone else is noticed", found("second"))

	// A steady stream of changes must not put the run off for ever.
	setLib(2, song("t1", "first", "X", "A"), song("t3", "third", "X", "A"))
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case changed <- struct{}{}:
				time.Sleep(5 * time.Millisecond)
			case <-stop:
				return
			}
		}
	}()
	defer close(stop)
	waitFor(t, "a download is indexed", found("third"))
}

func TestFillReplayGain(t *testing.T) {
	e := newEnv(t)
	tk := song("t1", "a", "X", "A")
	tk.ReplayGain = &core.ReplayGain{TrackGain: f64(-4), AlbumPeak: f64(1.1)}
	e.set(tk, song("t2", "b", "X", "A"))
	e.run(t)
	own := &core.ReplayGain{TrackGain: f64(1)}
	list := []*core.Track{{ID: "t1"}, nil, {ID: "t2"}, {ID: "gone"}, {}, {ID: "t1", ReplayGain: own}, {ID: "t1"}}
	if err := e.svc.FillReplayGain(context.Background(), list); err != nil {
		t.Fatal(err)
	}
	if rg := list[0].ReplayGain; rg == nil || *rg.TrackGain != -4 || *rg.AlbumPeak != 1.1 || rg.AlbumGain != nil || list[6].ReplayGain == nil {
		t.Fatalf("filled = %+v", rg)
	}
	if list[2].ReplayGain != nil || list[3].ReplayGain != nil || list[5].ReplayGain != own {
		t.Fatal("filled a track it shouldn't have")
	}
}

func TestRun_AScanUnderWayIsNotAWholeLibrary(t *testing.T) {
	ctx := context.Background()
	ready := func(e *env) bool {
		t.Helper()
		_, ok, err := e.svc.Search(ctx, "first", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for name, scan := range map[string]core.ScanStatus{
		"scanning":               {Scanning: true, Count: 1},
		"not scanned yet":        {},
		"not scanned, zero time": {LastScan: "0001-01-01T00:00:00Z"},
	} {
		e := newEnv(t)
		e.lib.scan = scan
		if scan.Scanning {
			e.set(song("t1", "first", "X", "A")) // the part found so far
		}
		e.run(t)
		if ready(e) {
			t.Errorf("%s: the index says it is complete", name)
		}
		e.lib.scan = core.ScanStatus{Count: 2, LastScan: "2027-01-01T00:00:00Z"}
		e.set(song("t1", "first", "X", "A"), song("t2", "second", "X", "A"))
		e.run(t)
		if !ready(e) {
			t.Errorf("%s: not complete after the scan", name)
		}
		// Later scans don't hide the index again.
		e.lib.scan.Scanning = true
		e.run(t)
		if !ready(e) {
			t.Errorf("%s: a later scan hides the index", name)
		}
	}
	// The scan ended while the library was being walked.
	e := newEnv(t)
	e.lib.scan.Scanning = true
	e.set(song("t1", "first", "X", "A"))
	e.lib.onWalk = func(int) { e.lib.scan = core.ScanStatus{Count: 9, LastScan: "2027-01-01T00:00:00Z"} }
	e.run(t)
	if ready(e) {
		t.Error("the start of the walk missed what was scanned later")
	}
	// A library that was scanned and is empty is complete.
	e = newEnv(t)
	e.lib.scan.LastScan = "2027-01-01T00:00:00Z"
	e.run(t)
	if !ready(e) {
		t.Error("an empty library is never complete")
	}
}

func TestStart_IndexesSoonAfterTheFirstScan(t *testing.T) {
	e := newEnv(t)
	e.svc.opt.ChangeDelay, e.svc.opt.PollEvery = 20*time.Millisecond, time.Hour
	e.lib.scan.Scanning = true
	ctx, cancel := context.WithCancel(context.Background())
	e.svc.Start(ctx, nil, 0, time.Hour)
	t.Cleanup(func() { cancel(); time.Sleep(100 * time.Millisecond) })
	walks := func() int { e.lib.mu.Lock(); defer e.lib.mu.Unlock(); return e.lib.walks }
	waitFor(t, "a first walk", func() bool { return walks() > 0 })
	time.Sleep(200 * time.Millisecond)
	if n := walks(); n > 2 {
		t.Errorf("walked %d times during the scan", n)
	}
	e.lib.mu.Lock()
	e.lib.scan = core.ScanStatus{Count: 1, LastScan: "2027-01-01T00:00:00Z"}
	e.set(song("t1", "first", "X", "A"))
	e.lib.mu.Unlock()
	waitFor(t, "the scanned library", func() bool {
		r, ok, err := e.svc.Search(ctx, "first", nil, 0, 0)
		return ok && err == nil && len(r.Tracks) == 1
	})
}

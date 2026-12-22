package playlistsync

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
)

type sharedEnv struct {
	src   *fakeSource
	dl    *fakeDownloader
	store *memStore
	svc   *Service
	now   int64
}

func newSharedEnv(ids ...string) *sharedEnv {
	e := &sharedEnv{src: &fakeSource{playlists: map[string]core.ExternalPlaylist{}}, dl: &fakeDownloader{}, store: newMemStore(), now: 1000}
	e.source(ids...)
	e.svc = NewService(e.src, fakeMatcher{}, e.dl, e.store, nil, func() int64 { return e.now }, seqID(), nil)
	return e
}

func (e *sharedEnv) source(ids ...string) {
	pl := core.ExternalPlaylist{Source: "spotify", ExternalID: "PL", Name: "P"}
	for _, id := range ids {
		pl.Tracks = append(pl.Tracks, track(id))
	}
	e.src.playlists["PL"] = pl
}

// songs lists a playlist as "title" or "title+who added it".
func (e *sharedEnv) songs(t *testing.T, id string) []string {
	t.Helper()
	det, err := e.svc.Detail(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, tr := range det.Tracks {
		s := tr.Title
		if tr.AddedBy != nil {
			s += "+" + tr.AddedBy.ID
		}
		out = append(out, s)
	}
	return out
}

func wantSongs(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("songs = %v, want %v", got, want)
	}
}

const plURL = "spotify:playlist:PL"

var ann = Actor{UserID: "ann"}

func TestReimportKeepsSongsPeopleAdded(t *testing.T) {
	e := newSharedEnv("a", "b", "c")
	ctx := context.Background()
	det, err := e.svc.ImportOnce(ctx, me, plURL)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"x", "y"} {
		if _, err := e.svc.AddTrack(ctx, ann, det.ID, track(id)); err != nil {
			t.Fatal(err)
		}
	}
	wantSongs(t, e.songs(t, det.ID), "a", "b", "c", "x+ann", "y+ann")

	// The source drops b, gains d and picks up x by itself.
	e.source("c", "x", "a", "d")
	again, err := e.svc.ImportOnce(ctx, me, plURL)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != det.ID {
		t.Fatal("a second import made a second playlist")
	}
	wantSongs(t, e.songs(t, det.ID), "c", "x+ann", "a", "d", "y+ann")

	// x stays when the source drops it again. Sync works the same way.
	e.source("a")
	if _, err := e.svc.Sync(ctx, me, det.ID); err != nil {
		t.Fatal(err)
	}
	wantSongs(t, e.songs(t, det.ID), "a", "x+ann", "y+ann")
}

func TestReimportKeepsSongsOfADeletedUser(t *testing.T) {
	have := []storedTrack{{ExternalResult: track("old")}, {ExternalResult: track("kept"), AddedAt: 5}}
	got := mergeSource(have, []core.ExternalResult{track("new")})
	if len(got) != 2 || got[0].ExternalID != "new" || got[1].ExternalID != "kept" {
		t.Fatalf("merged = %+v", got)
	}
}

func TestImportIsPerPerson(t *testing.T) {
	e := newSharedEnv("a")
	ctx := context.Background()
	mine, err := e.svc.ImportOnce(ctx, me, plURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddTrack(ctx, me, mine.ID, track("x")); err != nil {
		t.Fatal(err)
	}
	theirs, err := e.svc.Import(ctx, ann, plURL, false)
	if err != nil {
		t.Fatal(err)
	}
	if theirs.ID == mine.ID {
		t.Fatal("importing took over someone else's playlist")
	}
	wantSongs(t, e.songs(t, mine.ID), "a", "x+u1")
	if e.store.rows[mine.ID].OwnerID != "u1" || e.store.rows[theirs.ID].OwnerID != "ann" {
		t.Fatal("wrong owners")
	}
}

func TestSyncedPlaylistStaysAMirror(t *testing.T) {
	e := newSharedEnv("a", "b")
	ctx := context.Background()
	det, _ := e.svc.Import(ctx, me, plURL, false)
	if _, err := e.svc.AddTrack(ctx, me, det.ID, track("x")); !errors.Is(err, ErrNotEditable) {
		t.Fatalf("err = %v", err)
	}
	e.source("b")
	if _, err := e.svc.Sync(ctx, me, det.ID); err != nil {
		t.Fatal(err)
	}
	wantSongs(t, e.songs(t, det.ID), "b")
}

// Every kind of edit has to survive another one landing between its read and
// its save.
func TestEditsSurviveEachOther(t *testing.T) {
	ctx := context.Background()
	key := func(id string) core.TrackKey { return core.TrackKey{Source: "spotify", ExternalID: id} }
	for name, c := range map[string]struct {
		edit func(*sharedEnv, string) error
		want []string
	}{
		"add": {func(e *sharedEnv, id string) error {
			_, err := e.svc.AddTrack(ctx, me, id, track("mine"))
			return err
		}, []string{"a", "b", "late+ann", "mine+u1"}},
		"remove": {func(e *sharedEnv, id string) error {
			_, err := e.svc.RemoveTrack(ctx, id, "spotify", "a")
			return err
		}, []string{"b", "late+ann"}},
		"reorder": {func(e *sharedEnv, id string) error {
			_, err := e.svc.ReorderTracks(ctx, id, []core.TrackKey{key("b"), key("a")})
			return err
		}, []string{"b", "a", "late+ann"}},
		"reimport": {func(e *sharedEnv, id string) error {
			_, err := e.svc.ImportOnce(ctx, me, plURL)
			return err
		}, []string{"a", "b", "late+ann"}},
		"sync": {func(e *sharedEnv, id string) error {
			_, err := e.svc.Sync(ctx, me, id)
			return err
		}, []string{"a", "b", "late+ann"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSharedEnv("a", "b")
			det, err := e.svc.ImportOnce(ctx, me, plURL)
			if err != nil {
				t.Fatal(err)
			}
			e.store.beforeSave = func() {
				e.store.beforeSave = nil
				if _, err := e.svc.AddTrack(ctx, ann, det.ID, track("late")); err != nil {
					t.Error(err)
				}
			}
			if err := c.edit(e, det.ID); err != nil {
				t.Fatal(err)
			}
			wantSongs(t, e.songs(t, det.ID), c.want...)
		})
	}
}

func TestReorderKeepsRepeatedSongs(t *testing.T) {
	e := newSharedEnv("a", "b", "a")
	ctx := context.Background()
	det, _ := e.svc.ImportOnce(ctx, me, plURL)
	key := func(id string) core.TrackKey { return core.TrackKey{Source: "spotify", ExternalID: id} }
	for _, c := range []struct{ order, want []string }{
		{[]string{"b", "a", "a"}, []string{"b", "a", "a"}},
		{[]string{"a", "a", "a", "a"}, []string{"a", "a", "b"}},
		{[]string{"b"}, []string{"b", "a", "a"}},
	} {
		var order []core.TrackKey
		for _, id := range c.order {
			order = append(order, key(id))
		}
		if _, err := e.svc.ReorderTracks(ctx, det.ID, order); err != nil {
			t.Fatal(err)
		}
		wantSongs(t, e.songs(t, det.ID), c.want...)
	}
}

func TestUnreadableSongsAreNotOverwritten(t *testing.T) {
	e := newSharedEnv()
	ctx := context.Background()
	det, _ := e.svc.CreateManaged(ctx, me, "P")
	e.store.rows[det.ID].TracksJSON = `[{"source":`
	if _, err := e.svc.AddTrack(ctx, me, det.ID, track("x")); err == nil {
		t.Fatal("expected an error")
	}
	if got := e.store.rows[det.ID].TracksJSON; got != `[{"source":` {
		t.Fatalf("songs were overwritten: %s", got)
	}
}

func TestNothingDownloadsWithoutThePermission(t *testing.T) {
	ctx := context.Background()
	run := func(actor Actor) (calls []core.DownloadRequest) {
		e := newSharedEnv("a")
		det, err := e.svc.Import(ctx, actor, plURL, true)
		if err != nil {
			t.Fatal(err)
		}
		_ = e.svc.UpdateSettings(ctx, det.ID, true, 60, true)
		if _, err := e.svc.Sync(ctx, actor, det.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.DownloadMissing(ctx, actor, det.ID); err != nil {
			t.Fatal(err)
		}
		other := Actor{UserID: "other", CanDownload: actor.CanDownload}
		once, err := e.svc.ImportOnce(ctx, other, plURL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AddTrack(ctx, actor, once.ID, track("x")); err != nil {
			t.Fatal(err)
		}
		return e.dl.calls
	}
	if calls := run(ann); len(calls) != 0 {
		t.Fatalf("%d downloads by someone who may not", len(calls))
	}
	calls := run(me)
	if len(calls) != 5 {
		t.Fatalf("%d downloads, want 5", len(calls))
	}
	if calls[0].InitiatedBy != "u1" {
		t.Fatalf("initiated by %q", calls[0].InitiatedBy)
	}
}

func TestScheduledSyncAsksWhetherTheOwnerMayDownload(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		owner string
		may   func(context.Context, string) bool
		want  int
	}{
		{"owner may", "u1", func(_ context.Context, id string) bool { return id == "u1" }, 1},
		{"owner may not", "u1", func(context.Context, string) bool { return false }, 0},
		{"not wired", "u1", nil, 0},
		{"from before accounts", "", nil, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newSharedEnv("a")
			var told []string
			e.svc.WithDownloadCheck(c.may).WithSyncedHook(func(_ context.Context, id string) { told = append(told, id) })
			det, err := e.svc.Import(ctx, Actor{UserID: c.owner}, plURL, false)
			if err != nil {
				t.Fatal(err)
			}
			_ = e.svc.UpdateSettings(ctx, det.ID, true, 60, true)
			e.now += 3600
			NewScheduler(e.svc, time.Minute).tick(ctx)
			if len(e.dl.calls) != c.want {
				t.Fatalf("%d downloads, want %d", len(e.dl.calls), c.want)
			}
			if len(told) != 1 || told[0] != det.ID {
				t.Fatalf("told about %v", told)
			}
		})
	}
}

func TestCopyIsIndependent(t *testing.T) {
	e := newSharedEnv("a")
	ctx := context.Background()
	det, _ := e.svc.ImportOnce(ctx, me, plURL)
	if _, err := e.svc.AddTrack(ctx, me, det.ID, track("x")); err != nil {
		t.Fatal(err)
	}
	e.dl.calls = nil
	cp, err := e.svc.Copy(ctx, me, det.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cp.ID == det.ID || cp.Name != "P" || cp.Source != "local" || cp.Mode != "once" {
		t.Fatalf("copy = %+v", cp.SyncedPlaylist)
	}
	if _, err := e.svc.AddTrack(ctx, me, det.ID, track("later")); err != nil {
		t.Fatal(err)
	}
	wantSongs(t, e.songs(t, cp.ID), "a", "x")
	if len(e.dl.calls) != 1 { // only "later"
		t.Fatalf("copying downloaded something: %v", e.dl.calls)
	}
	if _, err := e.svc.Copy(ctx, me, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

// The stored form must stay readable as plain results, and the other way round.
func TestStoredTrackFormat(t *testing.T) {
	b, _ := json.Marshal(storedTrack{ExternalResult: track("a"), AddedBy: "u1", AddedAt: 7})
	var plain core.ExternalResult
	if err := json.Unmarshal(b, &plain); err != nil || !reflect.DeepEqual(plain, track("a")) {
		t.Fatalf("plain = %+v, %v", plain, err)
	}
	b, _ = json.Marshal(track("a"))
	var st storedTrack
	if err := json.Unmarshal(b, &st); err != nil || !reflect.DeepEqual(st, storedTrack{ExternalResult: track("a")}) {
		t.Fatalf("stored = %+v, %v", st, err)
	}
}

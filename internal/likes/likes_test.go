package likes

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/resolver"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/store/db"
	"github.com/maxjb-xyz/reverb/internal/taste"
)

type fakeResolver struct {
	addr  resolver.Addressing
	err   error
	calls int
}

func (f *fakeResolver) Resolve(context.Context, string) (resolver.Addressing, error) {
	f.calls++
	return f.addr, f.err
}

func setup(t *testing.T, res Resolver) (*Service, *taste.Service, *db.Queries, *time.Time) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/likes.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	n := 0
	idgen := func() string { n++; return fmt.Sprintf("id%06d", n) }
	at := time.Unix(1_800_000_000, 0)
	now := func() time.Time { return at }
	cat := catalog.NewService(st.Q(), now, idgen)
	ts := taste.NewService(st.Q(), cat, now, idgen)
	return NewService(st.Q(), cat, res, ts, now), ts, st.Q(), &at
}

func song(id, title string) core.Track {
	return core.Track{ID: id, Title: title, Artist: "Blur", Album: "Blur", DurationMs: 122_000}
}

func ids(ts []Track) string {
	s := ""
	for _, t := range ts {
		s += t.ID + " "
	}
	return s
}

func TestLikeListUnlike(t *testing.T) {
	s, _, _, at := setup(t, nil)
	ctx := context.Background()
	if err := s.Like(ctx, "u1", []core.Track{song("a", "Song 2")}); err != nil {
		t.Fatal(err)
	}
	*at = at.Add(time.Minute)
	if err := s.Like(ctx, "u1", []core.Track{song("b", "Beetlebum"), song("c", "Country Sad Ballad Man")}); err != nil {
		t.Fatal(err)
	}
	// Liking again doesn't move or duplicate it.
	if err := s.Like(ctx, "u1", []core.Track{song("a", "Song 2")}); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if ids(got) != "b c a " {
		t.Fatalf("order = %q, want newest first with a batch kept in order", ids(got))
	}
	if got[2].Title != "Song 2" || got[2].LikedAt != 1_800_000_000 {
		t.Fatalf("first like = %+v", got[2])
	}
	if other, _ := s.List(ctx, "u2"); len(other) != 0 {
		t.Fatalf("u2 sees u1's likes: %v", other)
	}
	if err := s.Unlike(ctx, "u1", "b"); err != nil {
		t.Fatal(err)
	}
	if err := s.Unlike(ctx, "u1", got[0].CatalogID); err != nil {
		t.Fatalf("unlike by catalog id: %v", err)
	}
	if err := s.Unlike(ctx, "u1", "nope"); err != nil {
		t.Fatalf("unliking an unknown song should be a no-op: %v", err)
	}
	if got, _ := s.List(ctx, "u1"); ids(got) != "c a " {
		t.Fatalf("after unlike = %q", ids(got))
	}
}

func TestLikeRejectsIncompleteSongs(t *testing.T) {
	s, _, _, _ := setup(t, nil)
	for _, in := range [][]core.Track{nil, {{ID: "a"}}, {{Title: "x"}}, {song("a", "ok"), {ID: "b", Title: "  "}}} {
		if err := s.Like(context.Background(), "u1", in); !errors.Is(err, ErrInvalid) {
			t.Errorf("Like(%v) = %v, want ErrInvalid", in, err)
		}
	}
	if got, _ := s.List(context.Background(), "u1"); len(got) != 0 {
		t.Fatalf("a rejected batch stored %v", got)
	}
}

func TestListFollowsSongsWhoseIDChanged(t *testing.T) {
	res := &fakeResolver{addr: resolver.Addressing{BackendID: "new", CoverArtID: "cov", Found: true}}
	s, _, q, _ := setup(t, res)
	ctx := context.Background()
	if err := s.Like(ctx, "u1", []core.Track{song("old", "Song 2")}); err != nil {
		t.Fatal(err)
	}
	// Nothing indexed yet: the like is shown as it was, without a lookup.
	got, _ := s.List(ctx, "u1")
	if ids(got) != "old " || got[0].Missing || res.calls != 0 {
		t.Fatalf("before indexing = %+v (%d lookups)", got, res.calls)
	}
	index := func(id, title string) {
		if err := q.UpsertLibraryTrack(ctx, db.UpsertLibraryTrackParams{LibraryTrackID: id, Title: title, Artist: "Blur", Epoch: 1}); err != nil {
			t.Fatal(err)
		}
	}
	index("other", "Something Else")
	if got, _ = s.List(ctx, "u1"); ids(got) != "new " || got[0].CoverArtID != "cov" || got[0].Title != "Song 2" {
		t.Fatalf("after the id changed = %+v", got)
	}
	// Once indexed under its new id, the library's own data is served.
	index("new", "Song 2 (Remaster)")
	calls := res.calls
	if got, _ = s.List(ctx, "u1"); ids(got) != "new " || got[0].Title != "Song 2 (Remaster)" || res.calls != calls {
		t.Fatalf("indexed = %+v, %d extra lookups", got, res.calls-calls)
	}
}

func TestLikeByCatalogIDStoresTheLibraryID(t *testing.T) {
	s, _, _, _ := setup(t, &fakeResolver{addr: resolver.Addressing{BackendID: "lib-9", Found: true}})
	if err := s.Like(context.Background(), "u1", []core.Track{song("trk_1", "Song 2")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(context.Background(), "u1"); ids(got) != "lib-9 " {
		t.Fatalf("stored %q", ids(got))
	}
}

func TestListMarksSongsThatLeftTheLibrary(t *testing.T) {
	res := &fakeResolver{}
	s, _, q, _ := setup(t, res)
	ctx := context.Background()
	if err := s.Like(ctx, "u1", []core.Track{song("gone", "Song 2")}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertLibraryTrack(ctx, db.UpsertLibraryTrackParams{LibraryTrackID: "other", Title: "x", Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(ctx, "u1"); len(got) != 1 || !got[0].Missing {
		t.Fatalf("got %+v, want the song kept and marked missing", got)
	}
	res.err = errors.New("library down")
	if got, _ := s.List(ctx, "u1"); len(got) != 1 || got[0].Missing {
		t.Fatalf("got %+v; an unreachable library must not mark songs missing", got)
	}
}

func TestLikesFeedTasteAndTakeBackThumbsDown(t *testing.T) {
	s, ts, _, at := setup(t, nil)
	ctx := context.Background()
	ref := taste.TrackRef{LibraryTrackID: "a", Title: "Song 2", Artist: "Blur", Album: "Blur", DurationMs: 122_000}
	fb, err := ts.SetFeedback(ctx, "u1", taste.FeedbackInput{TargetKind: taste.TargetTrack, TrackRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Like(ctx, "u1", []core.Track{song("a", "Song 2")}); err != nil {
		t.Fatal(err)
	}
	p, err := ts.Profile(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if p.HiddenTracks[fb.TargetKey] {
		t.Fatal("liking a song should take back its thumbs-down")
	}
	if got := p.TrackFor("a", "", ""); got == nil || got.Score != taste.DefaultWeights.Like {
		t.Fatalf("taste for the liked song = %+v", got)
	}
	// Years later the like still counts, at its floor.
	*at = at.Add(10 * 365 * 24 * time.Hour)
	if p, _ = ts.Profile(ctx, "u1"); p.TrackFor("a", "", "").Score != taste.DefaultWeights.Like*taste.DefaultWeights.LikeFloor {
		t.Fatalf("old like = %+v", p.TrackFor("a", "", ""))
	}
	if err := s.Unlike(ctx, "u1", "a"); err != nil {
		t.Fatal(err)
	}
	if p, _ = ts.Profile(ctx, "u1"); p.TrackFor("a", "", "") != nil {
		t.Fatal("unliking should take the signal back at once")
	}
}

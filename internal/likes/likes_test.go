package likes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/store/db"
	"github.com/maxjb-xyz/reverb/internal/taste"
)

// walkLib is a library that only lists its tracks.
type walkLib struct {
	library.LibraryAdapter
	tracks []library.IndexedTrack
}

func (l *walkLib) WalkTracks(_ context.Context, fn func([]library.IndexedTrack) error) error {
	return fn(l.tracks)
}

func (l *walkLib) ScanStatus(context.Context) (core.ScanStatus, error) {
	return core.ScanStatus{Count: len(l.tracks), LastScan: "2027-01-01T00:00:00Z"}, nil
}

type fakeBus struct{ events []Event }

func (b *fakeBus) Publish(ev events.Event) { b.events = append(b.events, ev.Payload.(Event)) }

type env struct {
	svc     *Service
	taste   *taste.Service
	cat     *catalog.Service
	idx     *libindex.Service
	q       *db.Queries
	st      *store.Store
	lib     *walkLib
	bus     *fakeBus
	backend string
	now     time.Time
}

var ctx = context.Background()

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/likes.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	e := &env{q: st.Q(), st: st, lib: &walkLib{}, bus: &fakeBus{}, backend: "one", now: time.Unix(1_800_000_000, 0)}
	if err := e.q.CreateRole(ctx, db.CreateRoleParams{ID: "r", Name: "r", Capabilities: "[]"}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"ann", "bob"} {
		if err := e.q.CreateUser(ctx, db.CreateUserParams{ID: u, Username: u, PasswordHash: "x", RoleID: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	idgen := func() string { n++; return fmt.Sprintf("id%05d", n) }
	now := func() time.Time { return e.now }
	e.cat = catalog.NewService(e.q, now, idgen)
	e.idx = libindex.New(st.DB(), func() (library.LibraryAdapter, []search.SearchSource) { return e.lib, nil }, now,
		libindex.Options{Backend: func() string { return e.backend }})
	e.taste = taste.NewService(e.q, e.cat, now, idgen)
	e.svc = New(Deps{DB: st.DB(), Catalog: e.cat, Index: e.idx, Taste: e.taste, Bus: e.bus, Now: now, NewID: idgen})
	e.taste.SetLikes(e.svc)
	return e
}

func (e *env) index(t *testing.T, tracks ...library.IndexedTrack) {
	t.Helper()
	e.lib.tracks = tracks
	e.now = e.now.Add(time.Second)
	if err := e.idx.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func (e *env) like(t *testing.T, user string, r Ref) Like {
	t.Helper()
	e.now = e.now.Add(time.Second)
	l, err := e.svc.Like(ctx, user, r)
	if err != nil {
		t.Fatalf("like %+v: %v", r, err)
	}
	return l
}

func (e *env) list(t *testing.T, user, kind string) []Like {
	t.Helper()
	p, err := e.svc.List(ctx, user, kind, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if int(p.Total) != len(p.Items) {
		t.Fatalf("total = %d with %d items", p.Total, len(p.Items))
	}
	return p.Items
}

func (e *env) changes(t *testing.T, user, since string, limit int) Changes {
	t.Helper()
	c, err := e.svc.Changes(ctx, user, since, limit)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func song(id, title, artist, album string) library.IndexedTrack {
	return library.IndexedTrack{
		Track: core.Track{
			ID: id, Title: title, Artist: artist, ArtistID: "ar-" + artist, Album: album, AlbumID: "al-" + album,
			CoverArtID: "cov-" + id, DurationMs: 200_000,
		},
		AlbumArtist: artist, AlbumArtistID: "ar-" + artist,
	}
}

func titles(list []Like) []string {
	out := []string{}
	for _, l := range list {
		out = append(out, l.Title)
	}
	return out
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

func track(id string) Ref { return Ref{Kind: KindTrack, LibraryID: id, Title: "sent by the client"} }

func TestLike_IsIdempotentAndListsNewestFirst(t *testing.T) {
	e := newEnv(t)
	e.index(t, song("1", "Hurt", "Cash", "IV"), song("2", "Song 2", "Blur", "Blur"))
	first := e.like(t, "ann", track("1"))
	e.like(t, "ann", track("2"))
	again := e.like(t, "ann", track("1"))
	if again.Key != first.Key || again.LikedAt != first.LikedAt {
		t.Fatalf("liking again changed the like: %+v then %+v", first, again)
	}
	got := e.list(t, "ann", KindTrack)
	equal(t, "list", titles(got), []string{"Song 2", "Hurt"})
	if got[1].Track == nil || got[1].Track.ID != "1" || got[1].LibraryID != "1" || got[1].CoverArtID != "cov-1" {
		t.Fatalf("liked library track = %+v, want it playable", got[1])
	}
	if len(e.bus.events) != 2 {
		t.Fatalf("%d events, want one per real change: %+v", len(e.bus.events), e.bus.events)
	}
}

func TestLikes_ArePerUser(t *testing.T) {
	e := newEnv(t)
	e.index(t, song("1", "Hurt", "Cash", "IV"))
	l := e.like(t, "ann", track("1"))
	if got := e.list(t, "bob", KindTrack); len(got) != 0 {
		t.Fatalf("bob sees %+v", got)
	}
	if err := e.svc.Unlike(ctx, "bob", KindTrack, l.Key, "1"); err != nil {
		t.Fatal(err)
	}
	if got := e.list(t, "ann", KindTrack); len(got) != 1 {
		t.Fatal("bob removed ann's like")
	}
	liked, err := e.svc.Lookup(ctx, "bob", []LookupItem{{ID: "x", Ref: Ref{Kind: KindTrack, LibraryID: "1"}}})
	if err != nil || len(liked) != 0 {
		t.Fatalf("bob's lookup = %v, %v", liked, err)
	}
	// A cursor from another user's feed starts bob's own over.
	c := e.changes(t, "bob", e.changes(t, "ann", "", 0).Cursor, 0)
	if !c.Reset || len(c.Added) != 0 {
		t.Fatalf("bob with ann's cursor = %+v", c)
	}
	for _, ev := range e.bus.events {
		if ev.TargetUserID != "ann" {
			t.Fatalf("event for %q", ev.TargetUserID)
		}
	}
}

func TestLike_RejectsWhatNamesNothing(t *testing.T) {
	e := newEnv(t)
	for _, r := range []Ref{{}, {Kind: "playlist", Title: "x"}, {Kind: KindTrack}, {Kind: KindArtist, Title: "  "}} {
		if _, err := e.svc.Like(ctx, "ann", r); !errors.Is(err, ErrInvalid) {
			t.Errorf("Like(%+v) = %v, want ErrInvalid", r, err)
		}
	}
	if err := e.svc.Unlike(ctx, "ann", "playlist", "x", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("Unlike of an unknown kind = %v", err)
	}
	// Only web links are kept as covers.
	if l := e.like(t, "ann", Ref{Kind: KindTrack, Title: "x", CoverURL: "javascript:alert(1)"}); l.CoverURL != "" {
		t.Errorf("cover = %q", l.CoverURL)
	}
}

func TestLikes_SurviveABackendSwap(t *testing.T) {
	e := newEnv(t)
	e.index(t, song("1", "Hurt", "Cash", "IV"), song("2", "Song 2", "Blur", "Blur"))
	e.like(t, "ann", track("1"))
	e.like(t, "ann", track("2"))
	e.like(t, "ann", Ref{Kind: KindAlbum, LibraryID: "al-IV", Title: "IV"})
	e.like(t, "ann", Ref{Kind: KindArtist, LibraryID: "ar-Cash", Title: "Cash"})
	cur := e.changes(t, "ann", "", 0).Cursor

	// The new library has other ids, and id 1 is now a different song.
	e.backend = "two"
	if _, err := e.svc.Changes(ctx, "ann", cur, 0); !errors.Is(err, libindex.ErrNotIndexed) {
		t.Fatalf("feed before the new library is indexed: %v", err)
	}
	if got := e.list(t, "ann", KindTrack); len(got) != 2 || got[0].Track != nil || got[0].LibraryID != "" {
		t.Fatalf("list before the new library is indexed = %+v, want the likes without old ids", got)
	}
	swapped := song("n-1", "Hurt", "Cash", "IV")
	swapped.AlbumID, swapped.AlbumArtistID, swapped.ArtistID = "n-al", "n-ar", "n-ar"
	e.index(t, swapped, song("1", "Other", "Someone", "Else"))

	got := e.list(t, "ann", KindTrack)
	if len(got) != 2 || got[1].Track == nil || got[1].Track.ID != "n-1" || got[0].Track != nil {
		t.Fatalf("after the swap = %+v", got)
	}
	if al := e.list(t, "ann", KindAlbum); al[0].LibraryID != "n-al" {
		t.Fatalf("album = %+v", al)
	}
	if ar := e.list(t, "ann", KindArtist); ar[0].LibraryID != "n-ar" {
		t.Fatalf("artist = %+v", ar)
	}
	if c := e.changes(t, "ann", cur, 0); c.Reset || len(c.Added) != 4 {
		t.Fatalf("feed after the swap = %+v, want all four with new library ids", c)
	}
}

func TestLike_ExternalTrackBecomesPlayable(t *testing.T) {
	e := newEnv(t)
	e.index(t)
	ext := Ref{
		Kind: KindTrack, Source: "deezer", ExternalID: "77", Title: "Hurt", Artist: "Cash", Album: "IV (Deluxe)", ISRC: "US1",
		DurationMs: 201_500, CoverURL: "https://img/x.jpg",
	}
	l := e.like(t, "ann", ext)
	if l.Track != nil || l.CoverURL != ext.CoverURL {
		t.Fatalf("external like = %+v", l)
	}
	cur := e.changes(t, "ann", "", 0).Cursor
	events := len(e.bus.events)

	e.index(t, song("9", "Hurt", "Cash", "IV"))
	e.svc.ReconcileAll(ctx)
	if len(e.bus.events) != events+1 || !e.bus.events[events].Resync {
		t.Fatalf("no resync event after the download: %+v", e.bus.events[events:])
	}
	c := e.changes(t, "ann", cur, 0)
	if len(c.Added) != 1 || c.Added[0].Key != l.Key || c.Added[0].Track == nil || c.Added[0].Track.ID != "9" {
		t.Fatalf("feed = %+v", c)
	}
	liked, err := e.svc.Lookup(ctx, "ann", []LookupItem{
		{ID: "lib", Ref: Ref{Kind: KindTrack, LibraryID: "9"}},
		{ID: "ext", Ref: Ref{Kind: KindTrack, Source: "deezer", ExternalID: "77"}},
		{ID: "no", Ref: Ref{Kind: KindTrack, Source: "deezer", ExternalID: "78"}},
	})
	if err != nil || len(liked) != 2 || liked["lib"] != l.Key || liked["ext"] != l.Key {
		t.Fatalf("lookup = %v, %v", liked, err)
	}
	// Liking the library copy is the same like.
	if again := e.like(t, "ann", track("9")); again.Key != l.Key || len(e.list(t, "ann", KindTrack)) != 1 {
		t.Fatalf("library copy became a second like: %+v", again)
	}
}

func TestReconcile_KeepsTheLinkedCopyWhenItIsRetagged(t *testing.T) {
	e := newEnv(t)
	e.index(t, song("1", "Hurt", "Cash", "IV"))
	e.like(t, "ann", track("1"))
	e.index(t, song("1", "Hurt (2002)", "Johnny Cash", "IV"))
	if got := e.list(t, "ann", KindTrack); got[0].Track == nil || got[0].Track.Title != "Hurt (2002)" {
		t.Fatalf("got %+v", got)
	}
	e.index(t, song("2", "Else", "Else", "Else"))
	if got := e.list(t, "ann", KindTrack); len(got) != 1 || got[0].LibraryID != "" {
		t.Fatalf("a deleted track must stay liked but not playable: %+v", got)
	}
}

func TestLookup_FindsASecondCopyAndNames(t *testing.T) {
	e := newEnv(t)
	e.index(t, song("1", "Hurt", "Cash", "IV"), song("2", "Hurt", "Cash", "IV"), song("3", "Else", "Cash", "IV"))
	l := e.like(t, "ann", track("1"))
	al := e.like(t, "ann", Ref{Kind: KindAlbum, Title: "÷", Artist: "Ed Sheeran", Source: "deezer", ExternalID: "5"})
	ar := e.like(t, "ann", Ref{Kind: KindArtist, Artist: "!!!"})
	liked, err := e.svc.Lookup(ctx, "ann", []LookupItem{
		{ID: "copy", Ref: Ref{Kind: KindTrack, LibraryID: "2"}},
		{ID: "else", Ref: Ref{Kind: KindTrack, LibraryID: "3"}},
		{ID: "divide", Ref: Ref{Kind: KindAlbum, Title: "÷", Artist: "Ed Sheeran"}},
		{ID: "plus", Ref: Ref{Kind: KindAlbum, Title: "+", Artist: "Ed Sheeran"}},
		{ID: "chk", Ref: Ref{Kind: KindArtist, Title: "!!!"}},
		{ID: "sunn", Ref: Ref{Kind: KindArtist, Title: "???"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(liked) != 3 || liked["copy"] != l.Key || liked["divide"] != al.Key || liked["chk"] != ar.Key {
		t.Fatalf("lookup = %v", liked)
	}
}

func TestList_Pages(t *testing.T) {
	e := newEnv(t)
	e.index(t)
	for i := range 7 {
		// Three share a moment, so the order can't rest on time alone.
		if i > 2 {
			e.now = e.now.Add(time.Second)
		}
		if _, err := e.svc.Like(ctx, "ann", Ref{Kind: KindTrack, Title: fmt.Sprint("t", i), Artist: "A"}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	cursor := ""
	for {
		p, err := e.svc.List(ctx, "ann", KindTrack, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		if p.Total != 7 {
			t.Fatalf("total = %d", p.Total)
		}
		got = append(got, titles(p.Items)...)
		if cursor = p.NextCursor; cursor == "" {
			break
		}
	}
	if len(got) != 7 {
		t.Fatalf("pages gave %q", got)
	}
	equal(t, "newest four", got[:4], []string{"t6", "t5", "t4", "t3"})
	slices.Sort(got)
	if len(slices.Compact(got)) != 7 {
		t.Fatalf("a like came twice: %q", got)
	}
	if _, err := e.svc.List(ctx, "ann", KindTrack, "nope", 0); !errors.Is(err, libindex.ErrBadCursor) {
		t.Fatalf("bad cursor: %v", err)
	}
	if _, err := e.svc.List(ctx, "ann", "x", "", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad kind: %v", err)
	}
}

func TestChanges_PagesAddedAndRemoved(t *testing.T) {
	e := newEnv(t)
	e.index(t)
	ref := func(n int) Ref { return Ref{Kind: KindTrack, Title: fmt.Sprint("t", n), Artist: "A"} }
	keys := map[int]string{}
	for i := range 5 {
		keys[i] = e.like(t, "ann", ref(i)).Key
	}
	unlike := func(n int) {
		t.Helper()
		if err := e.svc.Unlike(ctx, "ann", KindTrack, keys[n], ""); err != nil {
			t.Fatal(err)
		}
	}
	unlike(4)

	have := map[string]bool{}
	apply := func(c Changes) {
		if c.Reset {
			clear(have)
		}
		for _, l := range c.Added {
			have[l.Key] = true
		}
		for _, r := range c.Removed {
			delete(have, r.Key)
		}
	}
	first := e.changes(t, "ann", "", 2)
	if !first.HasMore || first.Reset || len(first.Added) != 2 {
		t.Fatalf("first page = %+v", first)
	}
	apply(first)
	unlike(0) // the client has it
	unlike(3) // it hasn't seen this one
	cur := first.Cursor
	for {
		c := e.changes(t, "ann", cur, 2)
		apply(c)
		cur = c.Cursor
		if !c.HasMore {
			break
		}
	}
	if len(have) != 2 || !have[keys[1]] || !have[keys[2]] {
		t.Fatalf("client has %v, want t1 and t2 of %v", have, keys)
	}
	if c := e.changes(t, "ann", cur, 0); len(c.Added)+len(c.Removed) != 0 || c.Reset {
		t.Fatalf("nothing changed, got %+v", c)
	}
	// Removed and liked again: only an addition.
	unlike(1)
	e.like(t, "ann", ref(1))
	if c := e.changes(t, "ann", cur, 0); len(c.Added) != 1 || len(c.Removed) != 0 {
		t.Fatalf("liked again = %+v", c)
	}
	if err := e.svc.Unlike(ctx, "ann", KindTrack, "never-liked", ""); err != nil {
		t.Fatalf("unliking what isn't liked: %v", err)
	}
	if _, err := e.svc.Changes(ctx, "ann", "nope", 0); !errors.Is(err, libindex.ErrBadCursor) {
		t.Fatalf("bad cursor: %v", err)
	}
}

func TestChanges_PrunedRemovalsStartOver(t *testing.T) {
	e := newEnv(t)
	e.index(t)
	a := e.like(t, "ann", Ref{Kind: KindTrack, Title: "a"})
	b := e.like(t, "ann", Ref{Kind: KindTrack, Title: "b"})
	e.like(t, "ann", Ref{Kind: KindTrack, Title: "c"})
	old := e.changes(t, "ann", "", 0).Cursor
	if err := e.svc.Unlike(ctx, "ann", KindTrack, a.Key, ""); err != nil {
		t.Fatal(err)
	}
	seen := e.changes(t, "ann", old, 0).Cursor
	e.now = e.now.Add(TombstoneTTL + time.Hour)
	if err := e.svc.Unlike(ctx, "ann", KindTrack, b.Key, ""); err != nil {
		t.Fatal(err)
	}
	if c := e.changes(t, "ann", old, 0); !c.Reset {
		t.Fatalf("old cursor = %+v, want a reset", c)
	} else {
		equal(t, "full sync", titles(c.Added), []string{"c"})
	}
	if c := e.changes(t, "ann", seen, 0); c.Reset || len(c.Removed) != 1 {
		t.Fatalf("recent cursor = %+v", c)
	}
}

func TestTaste_LikeLiftsAndUnlikeUndoes(t *testing.T) {
	e := newEnv(t)
	e.index(t, song("1", "Hurt", "Cash", "IV"), song("2", "Song 2", "Blur", "Blur"))
	profile := func() *taste.Profile {
		t.Helper()
		p, err := e.taste.Profile(ctx, "ann")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	profile() // cached; a like must drop it
	l := e.like(t, "ann", track("1"))
	p := profile()
	w := taste.DefaultWeights
	if got := p.TrackScore(l.Key); got != w.LikeTrack {
		t.Fatalf("liked track scores %v, want %v", got, w.LikeTrack)
	}
	if got := p.ArtistScore("cash"); got != w.LikeTrack {
		t.Fatalf("its artist scores %v", got)
	}
	if tt := p.TrackFor("1", "", ""); tt == nil || tt.Score != w.LikeTrack {
		t.Fatalf("the engine can't find the liked library track: %+v", tt)
	}
	if w.LikeTrack <= w.PlaylistAdd {
		t.Fatal("a like should count for more than a playlist add")
	}
	al := e.like(t, "ann", Ref{Kind: KindAlbum, LibraryID: "al-Blur", Title: "Blur"})
	ar := e.like(t, "ann", Ref{Kind: KindArtist, Title: "Blur"})
	if got := profile().ArtistScore("blur"); got != w.LikeAlbum+w.LikeArtist {
		t.Fatalf("artist with a liked album and like = %v", got)
	}
	// A like holds its value; it isn't an old event.
	e.now = e.now.Add(3 * 365 * 24 * time.Hour)
	if got := profile().TrackScore(l.Key); got != w.LikeTrack {
		t.Fatalf("after three years = %v", got)
	}
	for _, x := range []Like{l, al, ar} {
		if err := e.svc.Unlike(ctx, "ann", x.Kind, x.Key, ""); err != nil {
			t.Fatal(err)
		}
	}
	if p = profile(); p.TrackScore(l.Key) != 0 || p.ArtistScore("cash") != 0 || p.ArtistScore("blur") != 0 {
		t.Fatalf("scores left after unliking: %+v %+v", p.Tracks, p.Artists)
	}
}

func TestLikeAndThumbsDownExcludeEachOther(t *testing.T) {
	e := newEnv(t)
	e.index(t, song("1", "Hurt", "Cash", "IV"))
	hide := func(user string, in taste.FeedbackInput) {
		t.Helper()
		if _, err := e.taste.SetFeedback(ctx, user, in); err != nil {
			t.Fatal(err)
		}
	}
	hidden := func(user string) int {
		t.Helper()
		f, err := e.taste.ListFeedback(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return len(f)
	}
	down := taste.FeedbackInput{TargetKind: "track", TrackRef: taste.TrackRef{LibraryTrackID: "1", Title: "Hurt", Artist: "Cash", Album: "IV", DurationMs: 200_000}}
	noArtist := taste.FeedbackInput{TargetKind: "artist", TrackRef: taste.TrackRef{Artist: "Cash"}}

	hide("ann", down)
	hide("bob", down)
	e.like(t, "ann", track("1"))
	if hidden("ann") != 0 || hidden("bob") != 1 {
		t.Fatalf("after ann's like: ann hides %d, bob %d", hidden("ann"), hidden("bob"))
	}
	e.like(t, "bob", Ref{Kind: KindTrack, Title: "Other", Artist: "Cash"})
	hide("ann", down)
	if n := len(e.list(t, "ann", KindTrack)); n != 0 {
		t.Fatalf("ann still likes %d tracks after the thumbs-down", n)
	}
	if len(e.list(t, "bob", KindTrack)) != 1 {
		t.Fatal("ann's thumbs-down touched bob's likes")
	}

	// Also when like and thumbs-down know the recording under different names
	// of the same library track.
	e.svc.ReconcileAll(ctx)
	ext := e.like(t, "ann", Ref{Kind: KindTrack, Source: "deezer", ExternalID: "7", Title: "Hurt", Artist: "Cash", Album: "Best of", DurationMs: 201_000})
	if ext.LibraryID != "1" {
		t.Fatalf("external like not matched: %+v", ext)
	}
	if hidden("ann") != 0 {
		t.Fatal("liking the external version kept the thumbs-down")
	}
	hide("ann", down)
	if n := len(e.list(t, "ann", KindTrack)); n != 0 {
		t.Fatal("thumbs-down on the library track kept the external like")
	}

	e.like(t, "ann", Ref{Kind: KindArtist, Title: "Cash"})
	hide("ann", noArtist)
	if n := len(e.list(t, "ann", KindArtist)); n != 0 {
		t.Fatal("less of this artist kept the artist's like")
	}
	e.like(t, "ann", Ref{Kind: KindArtist, Title: "Cash"})
	p, err := e.taste.Profile(ctx, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if p.IsHidden("", "cash") {
		t.Fatal("liking the artist kept them hidden")
	}
}

func TestCatalogMerge_MovesLikes(t *testing.T) {
	e := newEnv(t)
	e.index(t)
	// Two entries for one song, until an identity ties them together.
	a := e.like(t, "ann", Ref{Kind: KindTrack, Source: "deezer", ExternalID: "1", Title: "Hurt", Artist: "Cash", Album: "IV", DurationMs: 200_000})
	b := e.like(t, "ann", Ref{Kind: KindTrack, Source: "spotify", ExternalID: "2", Title: "Hurt", Artist: "Cash", Album: "Best", DurationMs: 200_000})
	c := e.like(t, "bob", Ref{Kind: KindTrack, Source: "spotify", ExternalID: "2", Title: "Hurt", Artist: "Cash", Album: "Best", DurationMs: 200_000})
	if a.Key == b.Key || b.Key != c.Key {
		t.Fatalf("keys %q %q %q", a.Key, b.Key, c.Key)
	}
	curAnn, curBob := e.changes(t, "ann", "", 0).Cursor, e.changes(t, "bob", "", 0).Cursor
	merged, err := e.cat.CanonicalFor(ctx, catalog.Identity{Kind: "track", Source: "spotify", ExternalID: "2", Title: "Hurt", Artist: "Cash", Album: "IV", DurationMs: 200_000})
	if err != nil {
		t.Fatal(err)
	}
	loser := a.Key
	if merged == a.Key {
		loser = b.Key
	}
	if got := e.list(t, "ann", KindTrack); len(got) != 1 || got[0].Key != merged {
		t.Fatalf("ann after the merge = %+v", got)
	}
	if got := e.list(t, "bob", KindTrack); len(got) != 1 || got[0].Key != merged {
		t.Fatalf("bob after the merge = %+v", got)
	}
	if ch := e.changes(t, "ann", curAnn, 0); len(ch.Removed) != 1 || ch.Removed[0].Key != loser {
		t.Fatalf("ann's feed = %+v, want %s removed", ch, loser)
	}
	if ch := e.changes(t, "bob", curBob, 0); loser == b.Key && (len(ch.Removed) != 1 || len(ch.Added) != 1 || ch.Added[0].Key != merged) {
		t.Fatalf("bob's feed = %+v", ch)
	}
}

func TestDeletingAUserDeletesTheirLikes(t *testing.T) {
	e := newEnv(t)
	e.index(t)
	l := e.like(t, "ann", Ref{Kind: KindTrack, Title: "a"})
	e.like(t, "ann", Ref{Kind: KindTrack, Title: "b"})
	e.like(t, "bob", Ref{Kind: KindTrack, Title: "a"})
	if err := e.svc.Unlike(ctx, "ann", KindTrack, l.Key, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.q.DeleteUser(ctx, "ann"); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int{"likes": 1, "like_tombstones": 0, "like_state": 1} {
		var n int
		if err := e.st.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s has %d rows, want %d (%v)", table, n, want, err)
		}
	}
}

func TestLikes_WorkWithoutAnIndex(t *testing.T) {
	e := newEnv(t)
	e.svc = New(Deps{DB: e.st.DB(), Catalog: e.cat, Now: func() time.Time { return e.now }, NewID: func() string { return "gen" }})
	l := e.like(t, "ann", Ref{Kind: KindTrack, Title: "a", LibraryID: "1"})
	if got := e.list(t, "ann", KindTrack); len(got) != 1 || got[0].Key != l.Key {
		t.Fatalf("list = %+v", got)
	}
	if c := e.changes(t, "ann", "", 0); len(c.Added) != 1 {
		t.Fatalf("feed = %+v", c)
	}
}

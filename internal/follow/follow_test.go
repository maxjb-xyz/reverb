package follow

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/matching"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

var errDown = errors.New("source is down")

// fakeSource is a search source with artists and releases set by the test.
type fakeSource struct {
	registry.Plugin
	name    string
	artists map[string]string               // external id → name
	albums  map[string][]core.ExternalAlbum // artist id → releases
	order   []string                        // search order of artist ids
	err     error
	discos  int // GetArtistDiscography calls
	calls   int
	onDisco func()
	onFind  func()
}

func newSource(name string) *fakeSource {
	return &fakeSource{name: name, artists: map[string]string{}, albums: map[string][]core.ExternalAlbum{}}
}

func (f *fakeSource) artist(id, name string, albums ...core.ExternalAlbum) {
	f.artists[id] = name
	f.order = append(f.order, id)
	f.albums[id] = albums
}

func (f *fakeSource) add(id string, albums ...core.ExternalAlbum) {
	f.albums[id] = append(f.albums[id], albums...)
}

func (f *fakeSource) Name() string { return f.name }
func (f *fakeSource) Search(_ context.Context, q string, _ core.EntityType) ([]core.ExternalResult, error) {
	f.calls++
	if f.onFind != nil {
		f.onFind()
	}
	if f.err != nil {
		return nil, f.err
	}
	var out []core.ExternalResult
	for _, id := range f.order {
		if matching.Normalize(f.artists[id]) == matching.Normalize(q) {
			out = append(out, core.ExternalResult{Source: f.name, ExternalID: id, Title: f.artists[id], Type: core.EntityArtist})
		}
	}
	return out, nil
}
func (f *fakeSource) GetAlbum(context.Context, string) (core.ExternalAlbum, error) {
	f.calls++
	return core.ExternalAlbum{Tracks: make([]core.ExternalResult, 9)}, f.err
}
func (f *fakeSource) GetArtist(_ context.Context, id string) (core.ExternalArtist, error) {
	if f.err != nil {
		return core.ExternalArtist{}, f.err
	}
	return core.ExternalArtist{Source: f.name, ExternalID: id, Name: f.artists[id], CoverURL: "http://img/" + id}, nil
}
func (f *fakeSource) GetArtistDiscography(ctx context.Context, id string) ([]core.ExternalAlbum, error) {
	f.discos++
	f.calls++
	if f.onDisco != nil {
		f.onDisco()
	}
	if f.err != nil {
		return nil, f.err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out := make([]core.ExternalAlbum, len(f.albums[id]))
	for i, al := range f.albums[id] {
		al.Source = f.name
		if al.ExternalID == "" {
			al.ExternalID = f.name + ":" + al.Name
		}
		out[i] = al
	}
	return out, nil
}

type fakeLibrary struct {
	library.LibraryAdapter
	artists map[string]string
}

func (f fakeLibrary) GetArtist(_ context.Context, id string) (core.Artist, error) {
	if n, ok := f.artists[id]; ok {
		return core.Artist{ID: id, Name: n}, nil
	}
	return core.Artist{}, errors.New("no such artist")
}

type recorder struct{ sent []core.NotificationEvent }

func (r *recorder) Publish(ev events.Event) {
	r.sent = append(r.sent, ev.Payload.(core.NotificationEvent))
}

type world struct {
	t     *testing.T
	st    *store.Store
	s     *Service
	lib   fakeLibrary
	live  []search.SearchSource
	now   time.Time
	bus   *recorder
	users map[string]string
}

func newWorld(t *testing.T, sources ...*fakeSource) *world {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/follow.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, st: st, lib: fakeLibrary{artists: map[string]string{}}, bus: &recorder{}, users: map[string]string{},
		now: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	w.use(sources...)
	a := auth.NewService(st.Q(), func() time.Time { return w.now })
	if err := a.EnsureSeed(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"ann", "bob"} {
		id, err := a.CreateUser(context.Background(), u, "pw123456", "role-requester")
		if err != nil {
			t.Fatal(err)
		}
		w.users[u] = id
	}
	w.restart()
	return w
}

// restart builds the service anew on the same database.
func (w *world) restart() {
	w.s = New(w.st.DB(), func() (library.LibraryAdapter, []search.SearchSource) { return w.lib, w.live }, w.bus, func() time.Time { return w.now }, Options{})
	w.s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	w.s.jitter = func() float64 { return 0.5 }
}

func (w *world) use(sources ...*fakeSource) {
	w.live = nil
	for _, s := range sources {
		w.live = append(w.live, s)
	}
}

func (w *world) follow(user, source, id string) Artist {
	w.t.Helper()
	a, err := w.s.Follow(context.Background(), w.users[user], source, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return a
}

func (w *world) run() {
	w.t.Helper()
	if err := w.s.Run(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

// day moves on a day and runs the check.
func (w *world) day() {
	w.t.Helper()
	w.now = w.now.Add(24*time.Hour + time.Minute)
	w.run()
}

func (w *world) notes(user string) []db.Notification {
	w.t.Helper()
	rows, err := w.st.Q().ListNotificationsForUser(context.Background(), db.ListNotificationsForUserParams{UserID: w.users[user], Limit: 100})
	if err != nil {
		w.t.Fatal(err)
	}
	return rows
}

func (w *world) wantNotes(user string, titles ...string) {
	w.t.Helper()
	rows := w.notes(user)
	got := []string{}
	for i := len(rows) - 1; i >= 0; i-- {
		got = append(got, rows[i].Title+": "+rows[i].Body)
	}
	if fmt.Sprint(got) != fmt.Sprint(titles) {
		w.t.Fatalf("%s was told %q, want %q", user, got, titles)
	}
}

func (w *world) feed(user string) []Release {
	w.t.Helper()
	rels, err := w.s.NewReleases(context.Background(), w.users[user], 20)
	if err != nil {
		w.t.Fatal(err)
	}
	return rels
}

func album(name, date string) core.ExternalAlbum {
	return core.ExternalAlbum{Name: name, ReleaseDate: date, Kind: "album", TotalTracks: 10}
}

func single(name, date string) core.ExternalAlbum {
	al := album(name, date)
	al.Kind, al.TotalTracks = "single", 1
	return al
}

func TestFollowListUnfollowArePerUser(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Zed")
	dz.artist("2", "Björk")
	w := newWorld(t, dz)
	ctx := context.Background()
	zed := w.follow("ann", "deezer", "1")
	w.follow("ann", "deezer", "2")
	again := w.follow("ann", "deezer", "1")
	if again.ID != zed.ID {
		t.Fatalf("following twice made another artist: %+v %+v", zed, again)
	}

	list, total, err := w.s.List(ctx, w.users["ann"], "", 1, 0)
	if err != nil || total != 2 || len(list) != 1 || list[0].Name != "Björk" || list[0].Source != "deezer" || list[0].ExternalID != "2" || list[0].CoverURL == "" {
		t.Fatalf("page = %+v %d %v", list, total, err)
	}
	if list, _, _ := w.s.List(ctx, w.users["ann"], "", 1, 1); len(list) != 1 || list[0].Name != "Zed" {
		t.Fatalf("second page = %+v", list)
	}
	if list, total, _ := w.s.List(ctx, w.users["ann"], "bjork", 10, 0); total != 1 || len(list) != 1 {
		t.Fatalf("filtered = %+v %d", list, total)
	}
	if list, total, _ := w.s.List(ctx, w.users["bob"], "", 10, 0); total != 0 || len(list) != 0 {
		t.Fatalf("bob sees ann's follows: %+v", list)
	}
	if err := w.s.Unfollow(ctx, w.users["bob"], zed.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := w.s.Status(ctx, w.users["ann"], "deezer", "1", ""); !st.Following || st.ID != zed.ID {
		t.Fatalf("bob unfollowed for ann: %+v", st)
	}
	if st, _ := w.s.Status(ctx, w.users["bob"], "deezer", "1", ""); st.Following {
		t.Fatal("bob follows what ann follows")
	}
	if err := w.s.Unfollow(ctx, w.users["ann"], zed.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := w.s.Status(ctx, w.users["ann"], "deezer", "1", ""); st.Following {
		t.Fatal("still following")
	}
}

func TestFollowErrors(t *testing.T) {
	dz := newSource("deezer")
	w := newWorld(t, dz)
	ctx := context.Background()
	if _, err := w.s.Follow(ctx, w.users["ann"], "tidal", "1"); !errors.Is(err, ErrSource) {
		t.Fatalf("unknown source: %v", err)
	}
	dz.err = errDown
	if _, err := w.s.Follow(ctx, w.users["ann"], "deezer", "1"); !errors.Is(err, ErrUpstream) {
		t.Fatalf("source down: %v", err)
	}
	if _, err := w.s.Follow(ctx, w.users["ann"], "library", "nope"); !errors.Is(err, ErrUpstream) {
		t.Fatalf("no such library artist: %v", err)
	}
}

func TestDeletingAUserRemovesTheirFollows(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Zed")
	w := newWorld(t, dz)
	w.follow("ann", "deezer", "1")
	if err := w.st.Q().DeleteUser(context.Background(), w.users["ann"]); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := w.s.List(context.Background(), w.users["ann"], "", 10, 0); total != 0 {
		t.Fatalf("%d follows left", total)
	}
	w.run()
	if dz.discos != 0 {
		t.Fatal("checked an artist nobody follows")
	}
}

// A library artist and the same artist on a source are one follow, also after
// the library's ids changed.
func TestLibraryAndExternalAreOneArtist(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Zed", album("One", "2010-01-01"))
	w := newWorld(t, dz)
	w.lib.artists["lib-1"] = "Zed"
	ctx := context.Background()
	a := w.follow("ann", "library", "lib-1")
	w.run()
	if st, err := w.s.Status(ctx, w.users["ann"], "deezer", "1", ""); err != nil || st.ID != a.ID {
		t.Fatalf("external page: %+v %v", st, err)
	}
	if b := w.follow("bob", "deezer", "1"); b.ID != a.ID {
		t.Fatal("two rows for one artist")
	}
	delete(w.lib.artists, "lib-1")
	w.lib.artists["new-9"] = "ZED"
	if st, err := w.s.Status(ctx, w.users["ann"], "library", "new-9", ""); err != nil || st.ID != a.ID {
		t.Fatalf("after a library change: %+v %v", st, err)
	}
}

func TestListLinksToTheLibraryWhenItHasTheArtist(t *testing.T) {
	dz := newSource("deezer")
	dz.artist("1", "Zed")
	w := newWorld(t, dz)
	w.libraryTrack("Zed", "One", "Song")
	if a := w.follow("ann", "deezer", "1"); a.Source != "library" || a.ExternalID != "ar-Zed" {
		t.Fatalf("got %+v", a)
	}
}

func (w *world) libraryTrack(artist, albumName, title string) {
	w.t.Helper()
	if err := w.st.Q().UpsertLibraryTrack(context.Background(), db.UpsertLibraryTrackParams{
		LibraryTrackID: artist + albumName + title, Title: title, Artist: artist, ArtistKey: matching.ArtistKey(artist),
		ArtistID: "ar-" + artist, Album: albumName, AlbumID: "al-" + albumName,
	}); err != nil {
		w.t.Fatal(err)
	}
}

func TestNamesakesStayApart(t *testing.T) {
	dz, sp := newSource("deezer"), newSource("spotify")
	dz.artist("us", "Nirvana", album("Nevermind", "1991-09-24"))
	dz.artist("uk", "Nirvana", album("Local Anaesthetic", "1971-01-01"))
	sp.artist("sp-uk", "Nirvana", album("Local Anaesthetic", "1971-01-01"))
	sp.artist("sp-us", "Nirvana", album("Nevermind", "1991-09-24"))
	w := newWorld(t, dz, sp)
	us := w.follow("ann", "deezer", "us")
	uk := w.follow("bob", "deezer", "uk")
	if us.ID == uk.ID {
		t.Fatal("two artists of one name were merged")
	}
	w.run()
	ctx := context.Background()
	for id, want := range map[string]string{"sp-us": us.ID, "sp-uk": uk.ID} {
		a, err := w.st.Q().GetFollowedArtistByExternal(ctx, db.GetFollowedArtistByExternalParams{Source: "spotify", ExternalID: id})
		if err != nil || a.ID != want {
			t.Fatalf("%s = %+v %v, want %s", id, a, err, want)
		}
	}
	if st, _ := w.s.Status(ctx, w.users["ann"], "spotify", "sp-uk", "Nirvana"); st.Following {
		t.Fatal("ann follows the wrong Nirvana")
	}
}

func TestFollowingFromAnotherSourceComparesReleases(t *testing.T) {
	dz, sp := newSource("deezer"), newSource("spotify")
	dz.artist("us", "Nirvana", album("Nevermind", "1991-09-24"))
	sp.artist("sp-uk", "Nirvana", album("Local Anaesthetic", "1971-01-01"))
	sp.artist("sp-us", "Nirvana", album("Nevermind (Remastered)", "1991-09-24"))
	w := newWorld(t, dz)
	us := w.follow("ann", "deezer", "us")
	w.run() // Spotify isn't there yet
	w.use(dz, sp)
	if a := w.follow("bob", "spotify", "sp-uk"); a.ID == us.ID {
		t.Fatal("merged with a namesake")
	}
	if a := w.follow("bob", "spotify", "sp-us"); a.ID != us.ID {
		t.Fatal("the same artist got a second row")
	}
}

func TestPrefs(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if p, err := w.s.Prefs(ctx, w.users["ann"]); err != nil || !p.Notify {
		t.Fatalf("default = %+v %v", p, err)
	}
	if err := w.s.SetPrefs(ctx, w.users["ann"], Prefs{}); err != nil {
		t.Fatal(err)
	}
	if p, _ := w.s.Prefs(ctx, w.users["ann"]); p.Notify {
		t.Fatal("still on")
	}
	if p, _ := w.s.Prefs(ctx, w.users["bob"]); !p.Notify {
		t.Fatal("bob's setting changed")
	}
}

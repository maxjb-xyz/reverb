package libindex

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// onAlbum places a song on an album with an album artist.
func onAlbum(id, title, artist, albumID, album, albumArtist string, year int, added int64, genres ...string) library.IndexedTrack {
	return library.IndexedTrack{
		Track: core.Track{ID: id, Title: title, Artist: artist, ArtistID: "ar-" + artist, Album: album, AlbumID: albumID, DurationMs: 1000},
		Year:  year, Genres: genres, AddedAt: added, AlbumArtist: albumArtist, AlbumArtistID: "ar-" + albumArtist,
	}
}

func browseEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.lib.batches = [][]library.IndexedTrack{{
		onAlbum("t1", "Taxman", "The Beatles", "al-1", "Revolver", "The Beatles", 1966, 500, "Rock"),
		onAlbum("t2", "Eleanor Rigby", "The Beatles", "al-1", "Revolver", "The Beatles", 1966, 100, "rock", "Rock"),
		onAlbum("t3", "Hello", "Adele", "al-2", "25", "Adele", 2015, 300, "Pop"),
		// Another album called Revolver.
		onAlbum("t4", "Spin", "Zebra", "al-3", "Revolver", "Zebra", 1999, 200, "Hip-Hop"),
		// A compilation: one album, two artists, no album artist.
		{Track: core.Track{ID: "t5", Title: "One", Artist: "Adele", ArtistID: "ar-Adele", Album: "Hits", AlbumID: "al-4"}, AddedAt: 400, Genres: []string{"Pop"}},
		{Track: core.Track{ID: "t6", Title: "Two", Artist: "Zebra", ArtistID: "ar-Zebra", Album: "Hits", AlbumID: "al-4"}, AddedAt: 401, Genres: []string{"Hip Hop"}},
	}}
	e.run(t)
	return e
}

func (e *env) albums(t *testing.T, b Browse) string {
	t.Helper()
	list, _, err := e.svc.BrowseAlbums(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(list))
	for i, a := range list {
		ids[i] = a.ID
	}
	return strings.Join(ids, " ")
}

func (e *env) tracks(t *testing.T, b Browse) string {
	t.Helper()
	list, _, err := e.svc.BrowseTracks(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(list))
	for i, a := range list {
		ids[i] = a.ID
	}
	return strings.Join(ids, " ")
}

func TestBrowseAlbums_SortsAndFilters(t *testing.T) {
	e := browseEnv(t)
	for _, c := range []struct {
		name string
		b    Browse
		want string
	}{
		// al-1's first song is from 100: its later one doesn't make it new.
		{"newest", Browse{Sort: SortAdded, Desc: true}, "al-4 al-2 al-3 al-1"},
		{"oldest", Browse{Sort: SortAdded}, "al-1 al-3 al-2 al-4"},
		{"title, artist breaks ties", Browse{Sort: SortTitle}, "al-2 al-4 al-1 al-3"},
		{"title down", Browse{Sort: SortTitle, Desc: true}, "al-1 al-3 al-4 al-2"},
		{"artist ignores The", Browse{Sort: SortArtist}, "al-2 al-1 al-4 al-3"},
		{"year, unknown last", Browse{Sort: SortYear}, "al-1 al-3 al-2 al-4"},
		{"year down, unknown last", Browse{Sort: SortYear, Desc: true}, "al-2 al-3 al-1 al-4"},
		{"words in title and artist", Browse{Filter: Filter{Q: "beat revol"}, Sort: SortTitle}, "al-1"},
		{"no match", Browse{Filter: Filter{Q: "nothing"}}, ""},
		{"only symbols", Browse{Filter: Filter{Q: `"*`}}, ""},
		{"genre", Browse{Filter: Filter{Genre: "pop"}, Sort: SortTitle}, "al-2 al-4"},
		{"decade", Browse{Filter: Filter{FromYear: 1990, ToYear: 1999}}, "al-3"},
		{"up to a year leaves out unknown years", Browse{Filter: Filter{ToYear: 1999}, Sort: SortYear}, "al-1 al-3"},
		{"genre and words", Browse{Filter: Filter{Genre: "pop", Q: "adele"}}, "al-2"},
		{"second page", Browse{Sort: SortTitle, Limit: 2, Offset: 2}, "al-1 al-3"},
		{"past the end", Browse{Sort: SortTitle, Limit: 2, Offset: 9}, ""},
	} {
		if got := e.albums(t, c.b); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	list, total, err := e.svc.BrowseAlbums(context.Background(), Browse{Sort: SortTitle, Limit: 1, Offset: 1})
	if err != nil || total != 4 || len(list) != 1 {
		t.Fatalf("total = %d, %d rows, %v", total, len(list), err)
	}
	if a := list[0]; a.Artist != "Various Artists" || a.SongCount != 2 || a.ID != "al-4" {
		t.Fatalf("compilation = %+v", a)
	}
	if _, _, err := e.svc.BrowseAlbums(context.Background(), Browse{Sort: "size"}); !errors.Is(err, ErrBadBrowse) {
		t.Fatalf("unknown sort: %v", err)
	}
}

func TestBrowseTracks_SortsAndFilters(t *testing.T) {
	e := browseEnv(t)
	for _, c := range []struct {
		name string
		b    Browse
		want string
	}{
		{"title", Browse{}, "t2 t3 t5 t4 t1 t6"},
		{"newest", Browse{Sort: SortAdded, Desc: true}, "t1 t6 t5 t3 t4 t2"},
		{"artist", Browse{Sort: SortArtist}, "t3 t5 t1 t2 t6 t4"},
		{"year down", Browse{Sort: SortYear, Desc: true}, "t3 t4 t1 t2 t5 t6"},
		{"album name is searched too", Browse{Filter: Filter{Q: "revolver"}}, "t2 t4 t1"},
		{"genre, spelled two ways", Browse{Filter: Filter{Genre: "hip hop"}}, "t4 t6"},
		{"year", Browse{Filter: Filter{FromYear: 1966, ToYear: 1966}}, "t2 t1"},
	} {
		if got := e.tracks(t, c.b); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	got := strings.Fields(e.tracks(t, Browse{Sort: SortRandom, Offset: 3}))
	slices.Sort(got)
	if strings.Join(got, " ") != "t1 t2 t3 t4 t5 t6" {
		t.Fatalf("random: %v", got)
	}
}

func TestBrowseArtists(t *testing.T) {
	e := browseEnv(t)
	names := func(b Browse) string {
		t.Helper()
		list, total, err := e.svc.BrowseArtists(context.Background(), b)
		if err != nil || total < len(list) {
			t.Fatal(total, err)
		}
		out := make([]string, len(list))
		for i, a := range list {
			out[i] = a.Name
		}
		return strings.Join(out, ",")
	}
	if got := names(Browse{}); got != "Adele,The Beatles,Zebra" {
		t.Fatalf("by name: %s", got)
	}
	if got := names(Browse{Sort: SortAdded, Desc: true}); got != "Adele,Zebra,The Beatles" {
		t.Fatalf("by newest album: %s", got)
	}
	if got := names(Browse{Filter: Filter{Genre: "hip hop"}}); got != "Zebra" {
		t.Fatalf("by genre: %s", got)
	}
	if got := names(Browse{Filter: Filter{Q: "beat"}}); got != "The Beatles" {
		t.Fatalf("by words: %s", got)
	}
	// The server's own list has no Zebra: a guest, not one of its artists.
	e.lib.artists = []core.Artist{{ID: "ar-Adele", Name: "Adele"}, {ID: "ar-The Beatles", Name: "The Beatles"}}
	e.run(t)
	if got := names(Browse{}); got != "Adele,The Beatles" {
		t.Fatalf("guests left out: %s", got)
	}
	if r := e.search(t, "zebra"); len(r.Artists) != 1 {
		t.Fatalf("search still finds guests: %+v", r.Artists)
	}
}

func TestBrowse_NeedsACompleteCurrentIndex(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := e.svc.BrowseAlbums(ctx, Browse{}); !errors.Is(err, ErrNotIndexed) {
		t.Fatalf("before the first index: %v", err)
	}
	e = browseEnv(t)
	st, err := e.q.GetLibraryIndexState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Rows written before an upgrade have no sorting names yet.
	st.DocVersion--
	if err := saveState(ctx, e.q, st); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Genres(ctx); !errors.Is(err, ErrNotIndexed) {
		t.Fatalf("old format: %v", err)
	}
	before, err := e.svc.Changes(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	e.run(t)
	if got := e.albums(t, Browse{Sort: SortTitle}); got != "al-2 al-4 al-1 al-3" {
		t.Fatalf("after the rebuild: %s", got)
	}
	// Syncing clients have nothing new to fetch.
	after, err := e.svc.Changes(ctx, before.Cursor, 0)
	if err != nil || len(after.Tracks) != 0 {
		t.Fatalf("rewriting showed up in the change feed: %+v %v", after.Tracks, err)
	}
}

func TestGenresAndDecades(t *testing.T) {
	e := browseEnv(t)
	ctx := context.Background()
	gs, err := e.svc.Genres(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []Genre{
		{Key: "hip hop", Label: "Hip Hop", Tracks: 2, Albums: 2, CoverArtID: "al-3"},
		{Key: "pop", Label: "Pop", Tracks: 2, Albums: 2, CoverArtID: "al-2"},
		{Key: "rock", Label: "Rock", Tracks: 2, Albums: 1, CoverArtID: "al-1"},
	}
	if !slices.Equal(gs, want) {
		t.Fatalf("genres = %+v", gs)
	}
	ds, err := e.svc.Decades(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Decade{{2010, 1, 1, "al-2"}, {1990, 1, 1, "al-3"}, {1960, 2, 1, "al-1"}}; !slices.Equal(ds, want) {
		t.Fatalf("decades = %+v", ds)
	}

	// Songs leave and are retagged.
	b := e.lib.batches[0]
	b[2].Genres = []string{"Soul"}
	e.lib.batches = [][]library.IndexedTrack{b[:4]}
	e.run(t)
	gs, _ = e.svc.Genres(ctx)
	var keys []string
	for _, g := range gs {
		keys = append(keys, fmt.Sprintf("%s:%d", g.Key, g.Tracks))
	}
	if got := strings.Join(keys, " "); got != "rock:2 hip hop:1 soul:1" {
		t.Fatalf("after a change: %s", got)
	}
	if got := e.albums(t, Browse{Filter: Filter{Genre: "pop"}}); got != "" {
		t.Fatalf("old genre still has albums: %s", got)
	}
}

func (e *env) feature(t *testing.T, id string, energy, tempo float64, failed string) {
	t.Helper()
	if err := e.q.UpsertTrackFeatures(context.Background(), db.UpsertTrackFeaturesParams{
		LibraryTrackID: id, Model: "m", Energy: energy, Tempo: tempo, Error: failed, AnalyzedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	e.svc.moods = nil // don't wait for the kept answer to expire
}

func TestMoods(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var batch []library.IndexedTrack
	for i := range 240 {
		batch = append(batch, onAlbum(fmt.Sprintf("t%03d", i), "Song", "A", fmt.Sprintf("al-%02d", i/10), "Album", "A", 2000, int64(i+1)))
	}
	e.lib.batches = [][]library.IndexedTrack{batch}
	e.run(t)
	if ms, err := e.svc.Moods(ctx); err != nil || len(ms) != 0 || ms == nil {
		t.Fatalf("without analysis: %+v %v", ms, err)
	}
	for i := range 59 {
		switch {
		case i < 20: // two calm albums
			e.feature(t, fmt.Sprintf("t%03d", i), 0.2, 80, "")
		case i < 40: // loud, but tempo unknown for the second album
			e.feature(t, fmt.Sprintf("t%03d", i), 0.9, map[bool]float64{true: 128}[i < 30], "")
		default: // a few in the middle, the rest unknown or failed
			e.feature(t, fmt.Sprintf("t%03d", i), map[bool]float64{true: 0.6, false: 0.9}[i < 45], 100, "")
		}
	}
	if ms, _ := e.svc.Moods(ctx); len(ms) != 0 {
		t.Fatalf("59 of 240 songs is too few: %+v", ms)
	}
	e.feature(t, "t100", -1, 0, "") // energy unknown
	e.feature(t, "t101", 0.2, 0, "could not read the file")
	if ms, _ := e.svc.Moods(ctx); len(ms) != 0 {
		t.Fatalf("songs without a known energy don't count: %+v", ms)
	}
	e.feature(t, "t102", 0.6, 0, "")
	ms, err := e.svc.Moods(ctx)
	if err != nil || len(ms) != 2 {
		t.Fatalf("moods = %+v %v", ms, err)
	}
	if ms[0].Key != "calm" || ms[0].Tracks != 20 || ms[0].CoverArtID != "al-01" || ms[1].Key != "energetic" || ms[1].Tracks != 10 {
		t.Fatalf("moods = %+v", ms)
	}
	if got := e.albums(t, Browse{Filter: Filter{Mood: "calm"}}); got != "al-00 al-01" {
		t.Fatalf("calm albums: %s", got)
	}
	if got := e.albums(t, Browse{Filter: Filter{Mood: "energetic"}}); got != "al-02" {
		t.Fatalf("energetic albums: %s", got)
	}
	if _, total, _ := e.svc.BrowseTracks(ctx, Browse{Filter: Filter{Mood: "energetic"}}); total != 10 {
		t.Fatalf("energetic songs: %d", total)
	}
	if _, _, err := e.svc.BrowseTracks(ctx, Browse{Filter: Filter{Mood: "sad"}}); !errors.Is(err, ErrBadBrowse) {
		t.Fatalf("unknown mood: %v", err)
	}
}

func TestOnChange_OnlyWhenSomethingChanged(t *testing.T) {
	e := newEnv(t)
	calls := 0
	e.svc.opt.OnChange = func() { calls++ }
	e.lib.batches = [][]library.IndexedTrack{{tr("t1", "a", "X", 2000, "Rock"), tr("t2", "b", "X", 2000)}}
	for i, c := range []struct {
		do   func()
		want int
	}{
		{func() {}, 1},
		{func() {}, 1},
		{func() { e.lib.batches[0][0].Title = "c" }, 2},
		{func() { e.lib.batches[0] = e.lib.batches[0][:1] }, 3},
		{func() { e.lib.err = errors.New("down") }, 3},
	} {
		c.do()
		_ = e.svc.Run(context.Background())
		if calls != c.want {
			t.Fatalf("step %d: %d calls, want %d", i, calls, c.want)
		}
	}
}

func TestLocate(t *testing.T) {
	e := browseEnv(t)
	for _, c := range []struct{ name, title, artist, album, wantAlbum, wantArtist string }{
		{"by song", "spin", "zebra", "revolver", "al-3", "ar-Zebra"},
		{"on a compilation", "One", "Adele", "Hits", "al-4", "ar-Adele"},
		{"by names only", "", "The Beatles", "Revolver", "al-1", "ar-The Beatles"},
		{"song gone, album still there", "Unknown", "Adele", "25", "al-2", "ar-Adele"},
		{"same album name, artist not here", "", "Nobody", "Revolver", "", ""},
		{"artist only", "", "Zebra", "", "", "ar-Zebra"},
	} {
		p, err := e.svc.Locate(context.Background(), c.title, c.artist, c.album)
		if err != nil || p.AlbumID != c.wantAlbum || p.ArtistID != c.wantArtist {
			t.Errorf("%s: %+v %v", c.name, p, err)
		}
		if (p.AlbumID == "") != (p.AlbumCoverID == "") {
			t.Errorf("%s: cover %q for album %q", c.name, p.AlbumCoverID, p.AlbumID)
		}
	}
}

func TestSortKey(t *testing.T) {
	for in, want := range map[string]string{
		"The Beatles": "beatles", "A Day": "day", "The The": "the", "The": "the", "Björk": "bjork", "!!!": "!!!", "Abba Gold": "abba gold", "": "",
	} {
		if got := SortKey(in); got != want {
			t.Errorf("SortKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- 10k albums, 100k tracks (far fewer under the race detector) ---

const (
	hugeTracks = 100_000 / slowdown
	hugeAlbums = hugeTracks / 10
)

func hugeEnv(tb testing.TB) *env {
	tb.Helper()
	st, err := store.Open(tb.TempDir() + "/idx.db")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		tb.Fatal(err)
	}
	batches := syntheticLibrary(hugeTracks)
	rng := rand.New(rand.NewSource(2))
	i := 0
	for _, b := range batches {
		for j := range b {
			al := i / 10
			b[j].Year = 1950 + (al*7)%75
			b[j].AddedAt = 1_500_000_000 + int64((al*7919)%10_000)*3600
			b[j].TrackNumber = i%10 + 1
			b[j].Genres = []string{"Rock"}
			if g := rng.Intn(200); g > 80 {
				b[j].Genres = []string{fmt.Sprintf("Genre %d", g), "Pop"}
			}
			i++
		}
	}
	e := &env{q: st.Q(), lib: &fakeLib{batches: batches}}
	e.svc = New(st.DB(), func() (library.LibraryAdapter, []search.SearchSource) { return e.lib, nil }, time.Now, Options{}).NoPace()
	for _, what := range []string{fmt.Sprintf("first index of %d tracks", hugeTracks), "rebuild with nothing changed"} {
		start := time.Now()
		if err := e.svc.Run(context.Background()); err != nil {
			tb.Fatal(err)
		}
		tb.Logf("%s: %v", what, time.Since(start).Round(time.Millisecond))
	}
	// Audio analysis for every song, with real-sized embeddings.
	tx, err := st.DB().Begin()
	if err != nil {
		tb.Fatal(err)
	}
	blob := make([]byte, 2048)
	for _, b := range batches {
		for _, tk := range b {
			if _, err := tx.Exec(`INSERT INTO track_features (library_track_id, model, embedding, tempo, energy, analyzed_at) VALUES (?, 'm', ?, ?, ?, 1)`,
				tk.ID, blob, 60+rng.Float64()*120, rng.Float64()); err != nil {
				tb.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	return e
}

// TestBrowse_LargeLibrary pages through 10k albums and 100k songs. The time
// limit is generous: it catches a query that reads the whole library per row.
func TestBrowse_LargeLibrary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 100k-track index")
	}
	e := hugeEnv(t)
	ctx := context.Background()
	timed := func(name string, fn func() (int, int, error)) {
		t.Helper()
		start := time.Now()
		n, total, err := fn()
		took := time.Since(start)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%-34s %8v  %d of %d", name, took.Round(100*time.Microsecond), n, total)
		if took > 5*time.Second {
			t.Errorf("%s took %v", name, took)
		}
	}
	albums := func(b Browse) func() (int, int, error) {
		return func() (int, int, error) {
			l, total, err := e.svc.BrowseAlbums(ctx, b)
			return len(l), total, err
		}
	}
	tracks := func(b Browse) func() (int, int, error) {
		return func() (int, int, error) {
			l, total, err := e.svc.BrowseTracks(ctx, b)
			return len(l), total, err
		}
	}
	artists := func(b Browse) func() (int, int, error) {
		return func() (int, int, error) {
			l, total, err := e.svc.BrowseArtists(ctx, b)
			return len(l), total, err
		}
	}
	for _, sort := range []string{SortAdded, SortTitle, SortArtist, SortYear} {
		desc := sort == SortAdded || sort == SortYear
		timed("albums by "+sort, albums(Browse{Sort: sort, Desc: desc}))
		timed("albums by "+sort+", last page", albums(Browse{Sort: sort, Desc: desc, Offset: hugeAlbums - 100}))
		timed("songs by "+sort, tracks(Browse{Sort: sort, Desc: desc}))
		timed("songs by "+sort+", last page", tracks(Browse{Sort: sort, Desc: desc, Offset: hugeTracks - 100}))
		timed("songs by "+sort+", other way", tracks(Browse{Sort: sort, Desc: !desc}))
	}
	timed("albums, words", albums(Browse{Filter: Filter{Q: "ka"}, Sort: SortTitle}))
	timed("songs, words", tracks(Browse{Filter: Filter{Q: "ka"}, Sort: SortTitle}))
	timed("albums in a genre", albums(Browse{Filter: Filter{Genre: "rock"}, Sort: SortAdded, Desc: true}))
	timed("songs in a big genre", tracks(Browse{Filter: Filter{Genre: "rock"}, Sort: SortArtist}))
	timed("songs in a small genre", tracks(Browse{Filter: Filter{Genre: "genre 100"}, Sort: SortArtist}))
	timed("songs in a genre, shuffled", tracks(Browse{Filter: Filter{Genre: "rock"}, Sort: SortRandom, Limit: 200}))
	timed("songs in a decade", tracks(Browse{Filter: Filter{FromYear: 1990, ToYear: 1999}, Sort: SortTitle}))
	timed("moods, first time", func() (int, int, error) { l, err := e.svc.Moods(ctx); return len(l), len(l), err })
	timed("songs in a mood", tracks(Browse{Filter: Filter{Mood: "calm"}, Sort: SortTitle}))
	timed("albums in a mood", albums(Browse{Filter: Filter{Mood: "calm"}, Sort: SortTitle}))
	timed("artists", artists(Browse{}))
	timed("artists by newest", artists(Browse{Sort: SortAdded, Desc: true}))
	timed("artists in a genre", artists(Browse{Filter: Filter{Genre: "rock"}}))
	timed("genres", func() (int, int, error) { l, err := e.svc.Genres(ctx); return len(l), len(l), err })
	timed("decades", func() (int, int, error) { l, err := e.svc.Decades(ctx); return len(l), len(l), err })
	timed("moods", func() (int, int, error) { l, err := e.svc.Moods(ctx); return len(l), len(l), err })

	// Every album comes up exactly once over all pages, also with a sort full
	// of ties.
	seen := map[string]bool{}
	for off := 0; off < hugeAlbums; off += 500 {
		l, total, err := e.svc.BrowseAlbums(ctx, Browse{Sort: SortYear, Desc: true, Limit: 500, Offset: off})
		if err != nil || total != hugeAlbums {
			t.Fatal(total, err)
		}
		for _, a := range l {
			seen[a.ID] = true
		}
	}
	if len(seen) != hugeAlbums {
		t.Fatalf("paging saw %d of %d albums", len(seen), hugeAlbums)
	}
}

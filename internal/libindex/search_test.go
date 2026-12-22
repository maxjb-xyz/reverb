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
)

func song(id, title, artist, album string) library.IndexedTrack {
	return library.IndexedTrack{Track: core.Track{
		ID: id, Title: title, Artist: artist, ArtistID: "ar:" + artist, Album: album, AlbumID: "al:" + album, DurationMs: 200_000,
	}, Year: 2001}
}

func searchEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.lib.batches = [][]library.IndexedTrack{{
		song("t1", "One More Time", "Daft Punk", "Discovery"),
		song("t2", "Aerodynamic", "Daft Punk", "Discovery"),
		song("t3", "Around the World", "Daft Punk", "Homework"),
		song("t4", "Halo", "Beyoncé", "I Am... Sasha Fierce"),
		song("t5", "Halo of Flies", "Alice Cooper", "Killer"),
		song("t6", "Back in Black", "AC/DC", "Back in Black"),
		song("t7", "Hoppípolla", "Sigur Rós", "Takk..."),
		song("t8", "Don't Stop Me Now", "Queen", "Jazz"),
		song("t9", "Bohemian Rhapsody", "Queen", "A Night at the Opera"),
		song("t10", "Smells Like Teen Spirit", "Nirvana", "Nevermind"),
		song("t11", "Come Together", "The Beatles", "Abbey Road"),
		song("t12", "Beatles Medley", "Tribute Act", "Beatles Revival"),
		song("t13", "強く儚い者たち", "Cocco", "クムイウタ"),
		song("t14", "Enter Sandman", "Metallica", "Metallica"),
		song("t15", "1979", "The Smashing Pumpkins", "Mellon Collie"),
		song("t16", "Straße", "Ænima", "Øre"),
		song("t17", "With or Without You", "U2", "The Joshua Tree"),
	}}
	e.run(t)
	return e
}

func (e *env) run(t *testing.T) {
	t.Helper()
	e.now = e.now.Add(time.Second)
	if err := e.svc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (e *env) search(t *testing.T, q string) core.SearchResults {
	t.Helper()
	res, ok, err := e.svc.Search(context.Background(), q, nil, 0, 0)
	if err != nil || !ok {
		t.Fatalf("search %q: ok=%v err=%v", q, ok, err)
	}
	return res
}

func trackIDs(r core.SearchResults) []string {
	out := []string{}
	for _, t := range r.Tracks {
		out = append(out, t.ID)
	}
	return out
}

func TestSearch_FindsTheObviousThingFirst(t *testing.T) {
	e := searchEnv(t)
	for _, c := range []struct{ q, track string }{
		{"halo", "t4"},                   // exact before "Halo of Flies"
		{"one mo", "t1"},                 // as you type
		{"daft one", "t1"},               // across fields
		{"beyonce", "t4"},                // diacritics
		{"BEYONCÉ", "t4"},                // and case
		{"Beyonce\u0301", "t4"},          // decomposed accent
		{"hoppipolla", "t7"},             //
		{"ros sigur", "t7"},              // any order
		{"acdc", "t6"},                   // joined forms
		{"ac/dc", "t6"},                  //
		{"ac dc", "t6"},                  //
		{"dont stop", "t8"},              // apostrophes
		{"don’t stop", "t8"},             //
		{"onemoretime", "t1"},            // spaces left out
		{"強く", "t13"},                    // no spaces in the language
		{"儚い", "t13"},                    //
		{"strasse", "t16"},               // letters that don't decompose
		{"aenima", "t16"},                //
		{"ore", "t16"},                   //
		{"1979", "t15"},                  //
		{"u2", "t17"},                    // short names
		{"bohemain rapsody", "t9"},       // typos: swapped, missing
		{"metalica", "t14"},              //
		{"nirvena", "t10"},               //
		{"smels like teen spirt", "t10"}, //
		{"beyonxe", "t4"},                // wrong letter
		{"boheman", "t9"},                // a typo in an unfinished word
	} {
		if got := trackIDs(e.search(t, c.q)); len(got) == 0 || got[0] != c.track {
			t.Errorf("%q: tracks = %v, want %s first", c.q, got, c.track)
		}
	}
}

func TestSearch_AlbumsAndArtists(t *testing.T) {
	e := searchEnv(t)
	r := e.search(t, "daft punk")
	if len(r.Artists) != 1 || r.Artists[0].ID != "ar:Daft Punk" || r.Artists[0].Name != "Daft Punk" || r.Artists[0].AlbumCount != 2 {
		t.Fatalf("artists = %+v", r.Artists)
	}
	if len(r.Albums) != 2 || len(r.Tracks) != 3 {
		t.Fatalf("albums = %+v tracks = %v", r.Albums, trackIDs(r))
	}
	r = e.search(t, "discov")
	if len(r.Albums) != 1 || len(r.Artists) != 0 {
		t.Fatalf("results = %+v", r)
	}
	want := core.Album{ID: "al:Discovery", Name: "Discovery", Artist: "Daft Punk", ArtistID: "ar:Daft Punk", CoverArtID: "al:Discovery", Year: 2001, SongCount: 2, DurationMs: 400_000}
	if got := r.Albums[0]; got.ID != want.ID || got.Name != want.Name || got.Artist != want.Artist || got.ArtistID != want.ArtistID ||
		got.CoverArtID != want.CoverArtID || got.Year != want.Year || got.SongCount != want.SongCount || got.DurationMs != want.DurationMs {
		t.Fatalf("album = %+v, want %+v", got, want)
	}
	// A leading article doesn't cost the real artist its place.
	if r := e.search(t, "beatles"); len(r.Artists) != 1 || r.Artists[0].Name != "The Beatles" {
		t.Fatalf("artists = %+v", r.Artists)
	}
	if r := e.search(t, "metalica"); len(r.Artists) != 1 || len(r.Albums) != 1 {
		t.Fatalf("typo must find artist and album too: %+v", r)
	}
}

func TestSearch_RealMatchesBeatTypos(t *testing.T) {
	e := newEnv(t)
	e.lib.batches = [][]library.IndexedTrack{{
		song("typo", "Hells", "X", "A"), song("prefix", "Hellosphere", "X", "A"), song("exact", "Hello", "X", "A"), song("ctx", "Zed", "Hello", "A"),
	}}
	e.run(t)
	if got := trackIDs(e.search(t, "hello")); !slices.Equal(got, []string{"exact", "prefix", "ctx", "typo"}) {
		t.Fatalf("order = %v", got)
	}
}

func TestSearch_HostileQueries(t *testing.T) {
	e := searchEnv(t)
	for _, q := range []string{
		`"`, `""`, `"halo`, `halo"`, `halo*`, `*`, `^halo`, `title:halo`, `{title artist}: halo`, `halo OR 1=1`, `NOT halo`, `NEAR(halo flies, 2)`,
		`halo AND`, `(halo`, `halo)`, `-halo`, `'; DROP TABLE library_tracks; --`, "halo\x00", "\xff\xfe", `\`, `halo" OR "queen`, "+", "\u200b", "\u0301",
		strings.Repeat("halo ", 5000), strings.Repeat("x", 100_000), strings.Repeat("a/", 5000), strings.Repeat("強", 5000),
	} {
		if _, _, err := e.svc.Search(context.Background(), q, nil, 0, 0); err != nil {
			t.Errorf("%.40q: %v", q, err)
		}
	}
	if got := trackIDs(e.search(t, "halo OR queen")); len(got) != 0 {
		t.Fatalf("OR was read as an operator: %v", got)
	}
	if got := trackIDs(e.search(t, "halo")); len(got) != 2 {
		t.Fatalf("index damaged: %v", got)
	}
	// Nothing searchable: the index has no answer, rather than an empty one.
	if _, ok, _ := e.svc.Search(context.Background(), "!!!", nil, 0, 0); ok {
		t.Fatal(`"!!!" must be left to the library`)
	}
}

func TestSearch_TypesLimitAndOffset(t *testing.T) {
	e := newEnv(t)
	var batch []library.IndexedTrack
	for i := range 130 {
		batch = append(batch, song(fmt.Sprintf("t%03d", i), fmt.Sprintf("Song %03d", i), "Artist", "Album"))
	}
	e.lib.batches = [][]library.IndexedTrack{batch}
	e.run(t)
	ctx := context.Background()
	r := e.search(t, "song")
	if len(r.Tracks) != DefaultSearchLimit {
		t.Fatalf("default page = %d", len(r.Tracks))
	}
	var all []string
	for off := 0; ; off += 40 {
		r, _, err := e.svc.Search(ctx, "song", nil, 40, off)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Tracks) == 0 {
			break
		}
		all = append(all, trackIDs(r)...)
	}
	if len(all) != 130 || !slices.IsSorted(all) || len(slices.Compact(slices.Clone(all))) != 130 {
		t.Fatalf("pages lost or repeated rows: %d %v", len(all), all)
	}
	if r, _, _ := e.svc.Search(ctx, "song", nil, 5000, 0); len(r.Tracks) != MaxSearchLimit {
		t.Fatalf("limit not capped: %d", len(r.Tracks))
	}
	r, _, _ = e.svc.Search(ctx, "a", []core.EntityType{core.EntityArtist}, 0, 0)
	if len(r.Artists) != 1 || r.Tracks == nil || len(r.Tracks) != 0 || r.Albums == nil || len(r.Albums) != 0 {
		t.Fatalf("type=artist gave %+v", r)
	}
}

func TestSearch_FollowsTheLibrary(t *testing.T) {
	e := searchEnv(t)
	e.lib.batches = [][]library.IndexedTrack{{song("t1", "One Last Time", "Daft Punk", "Discovery"), song("new", "Veridis Quo", "Daft Punk", "Discovery")}}
	e.run(t)
	if got := trackIDs(e.search(t, "one more time")); slices.Contains(got, "t1") {
		t.Fatalf("old title still found: %v", got)
	}
	if got := trackIDs(e.search(t, "veridis")); !slices.Equal(got, []string{"new"}) {
		t.Fatalf("new track = %v", got)
	}
	if r := e.search(t, "queen"); len(r.Tracks)+len(r.Artists)+len(r.Albums) != 0 {
		t.Fatalf("removed artist still found: %+v", r)
	}
	if r := e.search(t, "discovery"); len(r.Albums) != 1 || r.Albums[0].SongCount != 2 {
		t.Fatalf("album = %+v", r.Albums)
	}
}

func TestSearch_NoAnswerUntilOneWalkCompleted(t *testing.T) {
	e := newEnv(t)
	e.lib.batches = [][]library.IndexedTrack{{song("t1", "Halo", "X", "A")}}
	e.lib.err = errors.New("connection reset")
	_ = e.svc.Run(context.Background())
	if _, ok, err := e.svc.Search(context.Background(), "halo", nil, 0, 0); ok || err != nil {
		t.Fatalf("a half-built index answered: ok=%v err=%v", ok, err)
	}
	e.lib.err = nil
	e.run(t)
	if got := trackIDs(e.search(t, "halo")); len(got) != 1 {
		t.Fatalf("tracks = %v", got)
	}
}

func TestSearch_ArtistNamesAndCoversFromTheLibrary(t *testing.T) {
	e := newEnv(t)
	tk := song("t1", "Duet", "Ann • Bob", "Songs")
	tk.ArtistID, tk.AlbumArtist, tk.AlbumArtistID = "a", "Ann", "a"
	tk.ArtistRefs = []library.ArtistRef{{ID: "a", Name: "Ann"}, {ID: "b", Name: "Bob"}, {ID: "a", Name: "Ann"}}
	e.lib.batches = [][]library.IndexedTrack{{tk}}
	e.lib.artists = []core.Artist{{ID: "a", Name: "Ann", CoverArtID: "ar-a", AlbumCount: 7}}
	e.run(t)
	if r := e.search(t, "ann"); len(r.Artists) != 1 || r.Artists[0].Name != "Ann" || r.Artists[0].CoverArtID != "ar-a" || r.Artists[0].AlbumCount != 7 {
		t.Fatalf("artists = %+v", r.Artists)
	}
	if r := e.search(t, "bob"); len(r.Artists) != 1 || r.Artists[0].ID != "b" || r.Artists[0].CoverArtID != "al:Songs" {
		t.Fatalf("artists = %+v", r.Artists)
	}
	// The artist list failing once keeps what is known.
	e.lib.artists, e.lib.artistErr = nil, errors.New("timeout")
	e.run(t)
	if r := e.search(t, "ann"); r.Artists[0].CoverArtID != "ar-a" || r.Artists[0].AlbumCount != 7 {
		t.Fatalf("artists = %+v", r.Artists)
	}
}

func TestSearch_CompilationIsVariousArtists(t *testing.T) {
	e := newEnv(t)
	e.lib.batches = [][]library.IndexedTrack{{song("t1", "a", "X", "Hits"), song("t2", "b", "Y", "Hits")}}
	e.run(t)
	if r := e.search(t, "hits"); len(r.Albums) != 1 || r.Albums[0].Artist != "Various Artists" || r.Albums[0].ArtistID != "" {
		t.Fatalf("albums = %+v", r.Albums)
	}
}

func TestEditDistance(t *testing.T) {
	for _, c := range []struct {
		typed, real string
		unfinished  bool
		want        int
	}{
		{"metalica", "metallica", false, 1}, {"quene", "queen", false, 1}, {"abc", "abd", false, -1}, {"queen", "queue", false, -1},
		{"quean", "queen", false, 1}, {"1978", "1979", false, -1}, {"boheman", "bohemian", false, 1}, {"bohmian", "bohemianism", true, 1},
		{"bohmian", "bohemianism", false, -1}, {"björk", "bjork", false, 1},
	} {
		if got := typos(c.typed, c.real, c.unfinished); got != c.want {
			t.Errorf("typos(%q, %q, %v) = %d, want %d", c.typed, c.real, c.unfinished, got, c.want)
		}
	}
}

// --- 50k tracks (far fewer under the race detector) ---

const largeTracks = 50_000 / slowdown

func syntheticLibrary(n int) [][]library.IndexedTrack {
	rng := rand.New(rand.NewSource(1))
	syl := strings.Fields("ka lo mi ren sha dor vel ti an gu pro ster ny qua fe zi om bel cra thu wen ix pa jo ur")
	vocab := make([]string, 12_000)
	for i := range vocab {
		for range 2 + rng.Intn(3) {
			vocab[i] += syl[rng.Intn(len(syl))]
		}
	}
	// Real titles reuse a few words a lot: draw words with a Zipf distribution.
	zipf := rand.NewZipf(rng, 1.1, 8, uint64(len(vocab)-1))
	name := func(words int) string {
		out := make([]string, words)
		for i := range out {
			out[i] = vocab[zipf.Uint64()]
		}
		return strings.Join(out, " ")
	}
	var batches [][]library.IndexedTrack
	var batch []library.IndexedTrack
	artist, album := "", ""
	for i := range n {
		if i%40 == 0 {
			artist = name(1 + rng.Intn(3))
		}
		if i%10 == 0 {
			album = name(1 + rng.Intn(4))
		}
		tk := song(fmt.Sprintf("id-%06d", i), name(1+rng.Intn(5)), artist, album)
		tk.AlbumID = fmt.Sprintf("al-%d", i/10)
		tk.ArtistID = fmt.Sprintf("ar-%d", i/40)
		tk.Genres = []string{"Rock"}
		batch = append(batch, tk)
		if len(batch) == 500 {
			batches, batch = append(batches, batch), nil
		}
	}
	return append(batches, batch)
}

func largeEnv(tb testing.TB) (*env, library.IndexedTrack) {
	tb.Helper()
	st, err := store.Open(tb.TempDir() + "/idx.db")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		tb.Fatal(err)
	}
	e := &env{q: st.Q(), lib: &fakeLib{batches: syntheticLibrary(largeTracks)}}
	e.svc = New(st.DB(), func() (library.LibraryAdapter, []search.SearchSource) { return e.lib, nil }, time.Now, Options{}).NoPace()
	start := time.Now()
	if err := e.svc.Run(context.Background()); err != nil {
		tb.Fatal(err)
	}
	tb.Logf("first index of %d tracks: %v", largeTracks, time.Since(start).Round(time.Millisecond))
	start = time.Now()
	if err := e.svc.Run(context.Background()); err != nil {
		tb.Fatal(err)
	}
	tb.Logf("rebuild with nothing changed: %v", time.Since(start).Round(time.Millisecond))
	return e, e.lib.batches[len(e.lib.batches)*2/5][123]
}

// typo drops a letter from the middle of the longest word.
func typo(s string) string {
	w := strings.Fields(s)
	slices.SortFunc(w, func(a, b string) int { return len(b) - len(a) })
	return strings.Replace(s, w[0], w[0][:len(w[0])/2]+w[0][len(w[0])/2+1:], 1)
}

func largeQueries(tk library.IndexedTrack) []struct{ name, q string } {
	return []struct{ name, q string }{
		{"one letter", "s"},
		{"two letters", "ka"},
		{"three letters", "kal"},
		{"artist", tk.Artist},
		{"title and artist", tk.Title + " " + tk.Artist},
		{"typo", typo(tk.Title) + " " + tk.Artist},
		{"no match", "zzyzx qqqqqqq"},
	}
}

// TestSearch_LargeLibrary checks search stays usable at 50k tracks. The limit
// is generous: it is there to catch a lookup that went quadratic, not noise.
func TestSearch_LargeLibrary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 50k-track index")
	}
	e, tk := largeEnv(t)
	for _, c := range largeQueries(tk) {
		start := time.Now()
		r := e.search(t, c.q)
		took := time.Since(start)
		t.Logf("%-17s %8v  %d tracks, %d albums, %d artists", c.name, took.Round(100*time.Microsecond), len(r.Tracks), len(r.Albums), len(r.Artists))
		if took > 3*time.Second {
			t.Errorf("%s took %v", c.name, took)
		}
		if (c.name == "typo" || c.name == "title and artist") && !slices.Contains(trackIDs(r), tk.ID) {
			t.Errorf("%s: %q didn't find %q by %q", c.name, c.q, tk.Title, tk.Artist)
		}
	}
}

func BenchmarkSearch50k(b *testing.B) {
	e, tk := largeEnv(b)
	for _, c := range largeQueries(tk) {
		b.Run(strings.ReplaceAll(c.name, " ", "_"), func(b *testing.B) {
			for range b.N {
				if _, _, err := e.svc.Search(context.Background(), c.q, nil, 0, 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

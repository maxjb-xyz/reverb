package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store"
)

// pagedLibrary has 1201 albums of one song each. It pages them like a Subsonic
// server and remembers what it was asked.
type pagedLibrary struct {
	*fakeLibrary
	albums []core.Album
	asked  []library.AlbumPage
	err    error
}

func newPagedLibrary() *pagedLibrary {
	l := &pagedLibrary{fakeLibrary: &fakeLibrary{}}
	for i := range 1201 {
		l.albums = append(l.albums, core.Album{ID: fmt.Sprintf("al-%04d", i), Name: fmt.Sprintf("Album %04d", i), Artist: fmt.Sprintf("The Band %d", i%3), Year: 1990 + i%20})
	}
	return l
}

func (l *pagedLibrary) GetAlbumsPage(_ context.Context, p library.AlbumPage) ([]core.Album, error) {
	l.asked = append(l.asked, p)
	return pageOf(slices.Clone(l.albums), min(p.Limit, 500), p.Offset), l.err
}

func (l *pagedLibrary) SearchPage(_ context.Context, q string, _ []core.EntityType, limit, offset int) (core.SearchResults, error) {
	return core.SearchResults{Tracks: []core.Track{{ID: fmt.Sprintf("%s/%d/%d", q, limit, offset)}}}, l.err
}

func (l *pagedLibrary) WalkTracks(_ context.Context, fn func([]library.IndexedTrack) error) error {
	var out []library.IndexedTrack
	for i, a := range l.albums {
		out = append(out, library.IndexedTrack{
			Track: core.Track{ID: "t-" + a.ID, Title: "Song", Artist: a.Artist, ArtistID: "ar-" + a.Artist, Album: a.Name, AlbumID: a.ID},
			Year:  a.Year, AddedAt: int64(10_000 - i), Genres: []string{"Rock"},
		})
	}
	return fn(out)
}

func pagedServer(t *testing.T) (*Server, *http.Cookie, *pagedLibrary, *libindex.Service) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/browse.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	lib := newPagedLibrary()
	idx := libindex.New(st.DB(), func() (library.LibraryAdapter, []search.SearchSource) { return lib, nil }, time.Now, libindex.Options{})
	authSvc, tok := seededAuthToken(t, st)
	return NewServer(Deps{Auth: authSvc, Library: lib, LibIndex: idx}), &http.Cookie{Name: sessionCookie, Value: tok}, lib, idx
}

// ids returns the ids of a bare-array answer.
func ids(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var rows []struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || rows == nil {
		t.Fatalf("not an array: %v %s", err, rec.Body.String())
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return strings.Join(out, " ")
}

func TestLibraryAlbums_TypeListsStayWithTheServer(t *testing.T) {
	srv, cookie, lib, idx := pagedServer(t)
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"recent", "frequent", "newest"} {
		if got := ids(t, doAuthed(t, srv, http.MethodGet, "/api/v1/library/albums?type="+typ+"&size=2", cookie)); got != "al1" {
			t.Fatalf("%s: %s", typ, got)
		}
	}
	if got := ids(t, doAuthed(t, srv, http.MethodGet, "/api/v1/library/albums?type=recent&size=2&offset=2", cookie)); got != "al-0002 al-0003" {
		t.Fatalf("with an offset: %s", got)
	}
	if lib.asked[0].Order != "recent" {
		t.Fatalf("asked for %+v", lib.asked)
	}
}

func TestLibraryAlbums_BrowsesTheWholeLibrary(t *testing.T) {
	srv, cookie, lib, idx := pagedServer(t)
	page := func(query string) (string, http.Header) {
		t.Helper()
		rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/albums?"+query, cookie)
		return ids(t, rec), rec.Header()
	}
	const (
		last   = "sort=added&limit=100&offset=1200"
		sorted = "sort=artist&order=desc&limit=2&offset=1"
		found  = "q=0777&sort=title"
		nineti = "decade=1990&limit=1&sort=title"
	)
	// Without an index the library server answers, whatever the question.
	want := map[string]string{last: "al-1200", sorted: "al-0005 al-0008", found: "al-0777", nineti: "al-0000"}
	for q, w := range want {
		got, h := page(q)
		if got != w || h.Get("X-Library-Source") != "library" {
			t.Errorf("library, %s: %s (%s)", q, got, h.Get("X-Library-Source"))
		}
	}
	if _, h := page(last); h.Get("X-Total-Count") != "" {
		t.Errorf("the server doesn't say how long its list is, got %s", h.Get("X-Total-Count"))
	}
	if _, h := page(nineti); h.Get("X-Total-Count") != "601" {
		t.Errorf("decade total = %s", h.Get("X-Total-Count"))
	}
	if _, _ = page("sort=year&decade=1990&limit=5"); lib.asked[len(lib.asked)-1] != (library.AlbumPage{Order: "byYear", Limit: 5, FromYear: 1999, ToYear: 1990}) {
		t.Errorf("newest year first: %+v", lib.asked[len(lib.asked)-1])
	}
	if rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/albums?genre=rock", cookie); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("genre without an index: %d", rec.Code)
	}

	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib.asked = nil
	want["genre=rock&sort=title&limit=1&offset=3"] = "al-0003"
	want["genre=jazz"] = ""
	want["sort=added&order=asc&limit=1"] = "al-1200"
	for q, w := range want {
		got, h := page(q)
		if got != w || h.Get("X-Library-Source") != "index" || h.Get("X-Total-Count") == "" {
			t.Errorf("index, %s: %s (%s)", q, got, h.Get("X-Library-Source"))
		}
	}
	if len(lib.asked) != 0 {
		t.Errorf("the library was still asked: %+v", lib.asked)
	}
	if _, h := page(last); h.Get("X-Total-Count") != "1201" {
		t.Errorf("total = %s", h.Get("X-Total-Count"))
	}
}

func TestLibraryTracksAndArtists_Browse(t *testing.T) {
	srv, cookie, _, idx := pagedServer(t)
	get := func(path string) *httptest.ResponseRecorder {
		return doAuthed(t, srv, http.MethodGet, "/api/v1/library/"+path, cookie)
	}
	if got := ids(t, get("tracks?limit=7&offset=14&sort=artist")); got != `""/7/14` {
		t.Fatalf("songs from the server: %s", got)
	}
	if got := ids(t, get("tracks?q=song")); got != "song/100/0" {
		t.Fatalf("song words from the server: %s", got)
	}
	if rec := get("tracks?decade=1990"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("songs of a decade without an index: %d", rec.Code)
	}
	if got := ids(t, get("artists?q=ART&limit=5")); got != "ar1" {
		t.Fatalf("artists from the server: %s", got)
	}
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec := get("tracks?sort=added&limit=2&offset=1199")
	if got := ids(t, rec); got != "t-al-1199 t-al-1200" || rec.Header().Get("X-Total-Count") != "1201" {
		t.Fatalf("songs from the index: %s of %s", got, rec.Header().Get("X-Total-Count"))
	}
	// No parameters: the whole list, as before.
	if got := ids(t, get("artists")); got != "ar1" {
		t.Fatalf("all artists: %s", got)
	}
}

func TestLibraryBrowse_BadRequests(t *testing.T) {
	srv, cookie, lib, idx := pagedServer(t)
	check := func(when string) {
		t.Helper()
		for _, q := range []string{"sort=size", "order=up", "limit=x", "limit=5&offset=-1", "decade=1995", "decade=90", "year=soon", "decade=1990&year=2001"} {
			if rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/albums?"+q, cookie); rec.Code != http.StatusBadRequest {
				t.Errorf("%s, %s: %d", when, q, rec.Code)
			}
		}
	}
	check("before the index")
	lib.err = errors.New("refused")
	if rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/albums?sort=title", cookie); rec.Code != http.StatusBadGateway {
		t.Errorf("library down: %d", rec.Code)
	}
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	check("with the index")
	if rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/tracks?mood=sad", cookie); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown mood: %d", rec.Code)
	}
}

func TestLibraryGroups(t *testing.T) {
	srv, cookie, _, idx := pagedServer(t)
	paths := map[string]string{
		"genres":  `{"genres":[{"key":"rock","label":"Rock","tracks":1201,"albums":1201,"coverArtId":"al-0000"}]}`,
		"decades": `{"decades":[{"decade":2000,"tracks":600,"albums":600,"coverArtId":"al-0010"},{"decade":1990,"tracks":601,"albums":601,"coverArtId":"al-0000"}]}`,
		"moods":   `{"moods":[]}`,
	}
	for p := range paths {
		if rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/"+p, cookie); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s before the index: %d", p, rec.Code)
		}
	}
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for p, want := range paths {
		if got := strings.TrimSpace(doAuthed(t, srv, http.MethodGet, "/api/v1/library/"+p, cookie).Body.String()); got != want {
			t.Errorf("%s = %s", p, got)
		}
	}
	for _, p := range []string{"genres", "decades", "moods", "tracks", "albums?sort=title", "artists?limit=1"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/library/"+p, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d", p, rec.Code)
		}
	}
}

func TestStatsRows_PointAtTheLibrary(t *testing.T) {
	srv, cookie, ownerID, playSvc := statsTestServer(t)
	seedPlay(t, playSvc, ownerID, "Song", "The Band 2", "Album 1199", 1000, 1000)
	seedPlay(t, playSvc, ownerID, "Gone", "Nobody", "Nothing", 900, 1000)
	rows := func(path string) []map[string]any {
		t.Helper()
		var out []map[string]any
		if err := json.Unmarshal(doAuthed(t, srv, http.MethodGet, "/api/v1/stats/"+path, cookie).Body.Bytes(), &out); err != nil || len(out) != 2 {
			t.Fatalf("%s: %v %v", path, out, err)
		}
		slices.SortFunc(out, func(a, b map[string]any) int { return -strings.Compare(a["Artist"].(string), b["Artist"].(string)) })
		return out
	}
	if r := rows("recent"); r[0]["libraryAlbumId"] != nil {
		t.Fatalf("no index to look in: %v", r)
	}
	other, _, _, idx := pagedServer(t)
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = other
	srv.deps.LibIndex = idx
	for _, path := range []string{"recent", "top/tracks", "top/artists", "top/albums"} {
		r := rows(path)
		if r[0]["libraryAlbumId"] != "al-1199" || r[0]["libraryArtistId"] != "ar-The Band 2" || r[0]["libraryCoverId"] == nil {
			t.Errorf("%s: %v", path, r[0])
		}
		if _, set := r[1]["libraryAlbumId"]; set {
			t.Errorf("%s: a row not in the library got a place: %v", path, r[1])
		}
	}
}

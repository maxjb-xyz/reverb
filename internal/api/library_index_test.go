package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/engine"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/mixes"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store"
)

// indexedLibrary is a library whose tracks can be walked. Its own search
// answers with one recognisable track, so a test can tell who answered.
type indexedLibrary struct {
	*fakeLibrary
	tracks    []library.IndexedTrack
	walkErr   error
	searchErr error
	searches  int
}

func (l *indexedLibrary) WalkTracks(_ context.Context, fn func([]library.IndexedTrack) error) error {
	if err := fn(l.tracks); err != nil {
		return err
	}
	return l.walkErr
}

func (l *indexedLibrary) Search(context.Context, string, []core.EntityType) (core.SearchResults, error) {
	l.searches++
	if l.searchErr != nil {
		return core.SearchResults{}, l.searchErr
	}
	return core.SearchResults{Tracks: []core.Track{{ID: "live-1"}, {ID: "live-2"}, {ID: "live-3"}}, Albums: []core.Album{}, Artists: []core.Artist{}}, nil
}

func indexedServer(t *testing.T) (*Server, *http.Cookie, *indexedLibrary, *libindex.Service) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/index.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	gain := -7.5
	lib := &indexedLibrary{fakeLibrary: &fakeLibrary{}, tracks: []library.IndexedTrack{
		{Track: core.Track{ID: "t1", Title: "Halo", Artist: "Beyoncé", ArtistID: "ar1", Album: "Fierce", AlbumID: "al1", ReplayGain: &core.ReplayGain{TrackGain: &gain}}, Genres: []string{"Pop"}},
		{Track: core.Track{ID: "t2", Title: "Halo of Flies", Artist: "Alice Cooper", ArtistID: "ar2", Album: "Killer", AlbumID: "al2"}},
	}}
	idx := libindex.New(st.DB(), func() (library.LibraryAdapter, []search.SearchSource) { return lib, nil }, time.Now, libindex.Options{})
	authSvc, tok := seededAuthToken(t, st)
	return NewServer(Deps{Auth: authSvc, Library: lib, LibIndex: idx}), &http.Cookie{Name: sessionCookie, Value: tok}, lib, idx
}

func searchIDs(t *testing.T, srv *Server, cookie *http.Cookie, query string) string {
	t.Helper()
	rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/search?"+query, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s = %d %s", query, rec.Code, rec.Body.String())
	}
	var res core.SearchResults
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Tracks == nil || res.Albums == nil || res.Artists == nil {
		t.Fatalf("%s: lists must not be null: %s", query, rec.Body.String())
	}
	ids := make([]string, len(res.Tracks))
	for i, tr := range res.Tracks {
		ids[i] = tr.ID
	}
	return strings.Join(ids, ",")
}

func TestLibrarySearch_IndexFirstLibraryAsFallback(t *testing.T) {
	srv, cookie, lib, idx := indexedServer(t)
	if got := searchIDs(t, srv, cookie, "q=halo"); got != "live-1,live-2,live-3" {
		t.Fatalf("before the first index: %s", got)
	}
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib.searches = 0
	if got := searchIDs(t, srv, cookie, "q=halo"); got != "t1,t2" || lib.searches != 0 {
		t.Fatalf("indexed: %s (%d library searches)", got, lib.searches)
	}
	if got := searchIDs(t, srv, cookie, "q=halo&limit=1&offset=1"); got != "t2" {
		t.Fatalf("second page: %s", got)
	}
	if got := searchIDs(t, srv, cookie, "q=halo&limit=1&offset=2"); got != "" || lib.searches != 0 {
		t.Fatalf("past the end: %q", got)
	}
	if got := searchIDs(t, srv, cookie, "q=halo&limit=abc&offset=-4"); got != "t1,t2" {
		t.Fatalf("odd paging: %q", got)
	}
	if got := searchIDs(t, srv, cookie, "q="+url.QueryEscape(`halo" OR *`)); got != "live-1,live-2,live-3" {
		t.Fatalf("no match in the index: %s", got)
	}
	// The library is down and the index knows nothing: an empty answer, as the
	// index gave, rather than an error.
	lib.searchErr = errors.New("refused")
	if got := searchIDs(t, srv, cookie, "q=zzzzzz"); got != "" {
		t.Fatalf("library down: %s", got)
	}
}

func TestLibrarySearch_JustDownloadedTrack(t *testing.T) {
	srv, cookie, lib, idx := indexedServer(t)
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	idx.MarkStale() // what a finished download does
	if got := searchIDs(t, srv, cookie, "q=halo"); got != "live-1,live-2,live-3" {
		t.Fatalf("while the index is behind: %s", got)
	}
	if got := searchIDs(t, srv, cookie, "q=halo&limit=1&offset=1"); got != "live-2" {
		t.Fatalf("paged library answer: %s", got)
	}
	lib.searchErr = errors.New("refused")
	if got := searchIDs(t, srv, cookie, "q=halo"); got != "t1,t2" {
		t.Fatalf("library down: %s", got)
	}
	lib.searchErr = nil
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := searchIDs(t, srv, cookie, "q=halo"); got != "t1,t2" {
		t.Fatalf("caught up: %s", got)
	}
}

func TestLibraryChanges(t *testing.T) {
	srv, cookie, lib, idx := indexedServer(t)
	get := func(query string) (int, libindex.Changes, string) {
		t.Helper()
		rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/changes"+query, cookie)
		var c libindex.Changes
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		return rec.Code, c, rec.Body.String()
	}
	if code, _, body := get(""); code != http.StatusServiceUnavailable || !strings.Contains(body, `"error"`) {
		t.Fatalf("not indexed yet = %d %s", code, body)
	}
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	code, c, body := get("?limit=1")
	if code != http.StatusOK || len(c.Tracks) != 1 || !c.HasMore || c.Reset || !strings.Contains(body, `"replayGain":{"trackGain":-7.5}`) || !strings.Contains(body, `"deleted":[]`) {
		t.Fatalf("first page = %d %s", code, body)
	}
	_, c, body = get("?limit=1&since=" + url.QueryEscape(c.Cursor))
	if len(c.Tracks) != 1 || c.Tracks[0].ID != "t2" || c.HasMore {
		t.Fatalf("second page = %s", body)
	}
	lib.tracks = lib.tracks[:1]
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, c, body = get("?since=" + url.QueryEscape(c.Cursor)); len(c.Tracks) != 0 || len(c.Deleted) != 1 || c.Deleted[0] != "t2" {
		t.Fatalf("after a deletion = %s", body)
	}
	if code, _, body := get("?since=nonsense"); code != http.StatusBadRequest || !strings.Contains(body, `"error"`) {
		t.Fatalf("bad cursor = %d %s", code, body)
	}
}

func TestLibraryChanges_NeedsASessionAndAnIndex(t *testing.T) {
	srv, _, _, _ := indexedServer(t)
	if rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/changes", &http.Cookie{Name: sessionCookie, Value: "nope"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session = %d", rec.Code)
	}
	srv, cookie := libTestServer(t, &fakeLibrary{})
	if rec := doAuthed(t, srv, http.MethodGet, "/api/v1/library/changes", cookie); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no index = %d", rec.Code)
	}
}

func TestReplayGain_OnPlaylistsAlbumsAndMixes(t *testing.T) {
	srv, cookie, _, idx := indexedServer(t)
	if err := idx.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	detail := func() []core.AlbumDetailTrack {
		return []core.AlbumDetailTrack{{Title: "Halo", LibraryTrack: &core.Track{ID: "t1"}}, {Title: "Missing"}}
	}
	srv.live.coverage = &fakeCoverage{album: core.AlbumDetail{Tracks: detail()}}
	rec := doAuthed(t, srv, http.MethodGet, "/api/v1/album/deezer/1", cookie)
	if !strings.Contains(rec.Body.String(), `"trackGain":-7.5`) {
		t.Fatalf("album = %d %s", rec.Code, rec.Body.String())
	}

	m := mixes.Mix{Items: []engine.Candidate{{Owned: true, Track: &core.Track{ID: "t1"}}, {}}}
	srv.fillMixGain(httpRequest(t), m)
	if m.Items[0].Track.ReplayGain == nil {
		t.Fatal("a saved mix must gain it")
	}

	svc := &fakeSync{detail: core.SyncedPlaylistDetail{SyncedPlaylist: core.SyncedPlaylist{ID: "p1"}, Tracks: detail()}}
	psrv, pcookie := syncTestServer(t, svc)
	psrv.deps.LibIndex = idx
	rec = doAuthed(t, psrv, http.MethodGet, "/api/v1/playlists/p1", pcookie)
	if !strings.Contains(rec.Body.String(), `"trackGain":-7.5`) {
		t.Fatalf("playlist = %d %s", rec.Code, rec.Body.String())
	}
}

func httpRequest(t *testing.T) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/follow"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/search"
	"github.com/maxjb-xyz/reverb/internal/store"
)

// followSource is a source with one artist, "1", and one recent release.
type followSource struct {
	registry.Plugin
	err error
}

func (f *followSource) Name() string { return "deezer" }
func (f *followSource) Search(context.Context, string, core.EntityType) ([]core.ExternalResult, error) {
	return nil, f.err
}
func (f *followSource) GetAlbum(context.Context, string) (core.ExternalAlbum, error) {
	return core.ExternalAlbum{}, f.err
}
func (f *followSource) GetArtist(_ context.Context, id string) (core.ExternalArtist, error) {
	return core.ExternalArtist{Source: "deezer", ExternalID: id, Name: "Zed"}, f.err
}
func (f *followSource) GetArtistDiscography(context.Context, string) ([]core.ExternalAlbum, error) {
	return []core.ExternalAlbum{{Source: "deezer", ExternalID: "al1", Name: "New", Kind: "album", TotalTracks: 8,
		ReleaseDate: time.Now().UTC().AddDate(0, 0, -2).Format(time.DateOnly)}}, f.err
}

func followTestServer(t *testing.T) (srv *Server, src *followSource, svc *follow.Service, ann, bob *http.Cookie) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/follow.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	authSvc, tok := seededAuthToken(t, st)
	bobID, err := authSvc.CreateUser(context.Background(), "bob", "pw123456", "role-requester")
	if err != nil {
		t.Fatal(err)
	}
	bobTok, err := authSvc.CreateSession(context.Background(), bobID)
	if err != nil {
		t.Fatal(err)
	}
	src = &followSource{}
	svc = follow.New(st.DB(), func() (library.LibraryAdapter, []search.SearchSource) {
		return nil, []search.SearchSource{src}
	}, nil, time.Now, follow.Options{Pace: time.Nanosecond})
	srv = NewServer(Deps{Auth: authSvc, Follow: svc, Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader")})
	return srv, src, svc, &http.Cookie{Name: sessionCookie, Value: tok}, &http.Cookie{Name: sessionCookie, Value: bobTok}
}

func TestFollowingAPI(t *testing.T) {
	srv, _, svc, ann, bob := followTestServer(t)
	call := func(c *http.Cookie, method, path, body string, code int, want ...string) string {
		t.Helper()
		rec := do(t, srv, c, method, "/api/v1/following"+path, body)
		got := strings.TrimSpace(rec.Body.String())
		if rec.Code != code {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, got, code)
		}
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Fatalf("%s %s = %s, want %s", method, path, got, w)
			}
		}
		return got
	}

	call(ann, "GET", "", "", 200, `{"artists":[],"total":0}`)
	call(ann, "GET", "/releases", "", 200, `{"releases":[]}`)
	var a follow.Artist
	if err := json.Unmarshal([]byte(call(ann, "POST", "", `{"source":"deezer","externalId":"1"}`, 200)), &a); err != nil || a.ID == "" || a.Name != "Zed" {
		t.Fatalf("followed %+v %v", a, err)
	}
	call(ann, "GET", "", "", 200, `"name":"Zed"`, `"total":1`, `"source":"deezer"`, `"externalId":"1"`)
	call(ann, "GET", "?q=nobody", "", 200, `"total":0`)
	call(ann, "GET", "?limit=1&offset=1", "", 200, `{"artists":[],"total":1}`)
	call(ann, "GET", "/status?source=deezer&externalId=1", "", 200, `"following":true`, a.ID)

	if err := svc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	call(ann, "GET", "/releases", "", 200, `"externalId":"al1"`, `"artist":"Zed"`, `"state":"none"`, `"totalTracks":8`)

	// Bob sees nothing of it and can't undo it.
	call(bob, "GET", "", "", 200, `"total":0`)
	call(bob, "GET", "/releases", "", 200, `{"releases":[]}`)
	call(bob, "GET", "/status?source=deezer&externalId=1", "", 200, `{"following":false}`)
	call(bob, "DELETE", "/"+a.ID, "", 200, `{"following":false}`)
	call(ann, "GET", "/status?source=deezer&externalId=1", "", 200, `"following":true`)
	call(ann, "PUT", "/prefs", `{"notify":false}`, 200, `{"notify":false}`)
	call(ann, "GET", "/prefs", "", 200, `{"notify":false}`)
	call(bob, "GET", "/prefs", "", 200, `{"notify":true}`)

	call(ann, "DELETE", "/"+a.ID, "", 200, `{"following":false}`)
	call(ann, "GET", "", "", 200, `"total":0`)
}

func TestFollowingAPIErrors(t *testing.T) {
	srv, src, _, ann, _ := followTestServer(t)
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "", `{"source":"deezer"}`, 400},
		{"POST", "", `nope`, 400},
		{"POST", "", `{"source":"tidal","externalId":"1"}`, 400},
		{"GET", "/status?source=deezer", "", 400},
		{"PUT", "/prefs", `{}`, 400},
	} {
		if rec := do(t, srv, ann, tc.method, "/api/v1/following"+tc.path, tc.body); rec.Code != tc.code || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s %s %s = %d %s, want %d", tc.method, tc.path, tc.body, rec.Code, rec.Body.String(), tc.code)
		}
	}
	src.err = errors.New("secret upstream detail")
	rec := do(t, srv, ann, "POST", "/api/v1/following", `{"source":"deezer","externalId":"1"}`)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("source down = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, srv, &http.Cookie{Name: sessionCookie, Value: "x"}, "GET", "/api/v1/following", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("signed out = %d", rec.Code)
	}
	srv.deps.Follow = nil
	if rec := do(t, srv, ann, "GET", "/api/v1/following", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without the service = %d", rec.Code)
	}
}

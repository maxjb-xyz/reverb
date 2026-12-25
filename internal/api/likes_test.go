package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/likes"
)

func TestLikesEndpoints(t *testing.T) {
	srv, cookie, _, st := tasteTestServer(t)
	cat := catalog.NewService(st.Q(), time.Now, func() string { return "00000000-0000-0000-0000-0000000000ab" })
	srv.deps.Likes = likes.NewService(st.Q(), cat, nil, srv.deps.Taste, time.Now)

	if rec := do(t, srv, cookie, http.MethodPut, "/api/v1/likes", `{"tracks":[{"id":"a","title":"Hurt","artist":"Johnny Cash"}]}`); rec.Code != http.StatusNoContent {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{`{}`, `{"tracks":[{"id":"a"}]}`, `nope`} {
		if rec := do(t, srv, cookie, http.MethodPut, "/api/v1/likes", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("PUT %s = %d, want 400", bad, rec.Code)
		}
	}
	list := func() (out struct{ Tracks []likes.Track }) {
		rec := do(t, srv, cookie, http.MethodGet, "/api/v1/likes", "")
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || out.Tracks == nil {
			t.Fatalf("GET = %d %s", rec.Code, rec.Body)
		}
		return out
	}
	if got := list(); len(got.Tracks) != 1 || got.Tracks[0].ID != "a" || got.Tracks[0].CatalogID == "" || got.Tracks[0].LikedAt == 0 {
		t.Fatalf("list = %+v", got)
	}
	if rec := do(t, srv, cookie, http.MethodDelete, "/api/v1/likes/a", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d", rec.Code)
	}
	if got := list(); len(got.Tracks) != 0 {
		t.Fatalf("after unlike = %+v", got)
	}
	bogus := &http.Cookie{Name: sessionCookie, Value: "bogus"}
	if rec := do(t, srv, bogus, http.MethodGet, "/api/v1/likes", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("signed out = %d, want 401", rec.Code)
	}
}

func TestStreamOpts(t *testing.T) {
	for q, want := range map[string]core.StreamOpts{
		"":                             {},
		"?format=mp3":                  {},
		"?maxBitRate=0":                {},
		"?maxBitRate=x":                {},
		"?maxBitRate=160":              {MaxBitRate: 160, Format: "mp3"},
		"?maxBitRate=9999&format=opus": {MaxBitRate: 320, Format: "opus"},
		"?maxBitRate=1&format=../../x": {MaxBitRate: 32, Format: "mp3"},
	} {
		if got := streamOpts(httptest.NewRequest(http.MethodGet, "/s"+q, nil)); got != want {
			t.Errorf("%q = %+v, want %+v", q, got, want)
		}
	}
}

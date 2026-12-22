package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/catalog"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/likes"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/taste"
)

// likesTestServer has two signed-in users.
func likesTestServer(t *testing.T) (srv *Server, ann, bob *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(t.TempDir() + "/likes.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	authSvc, tok := seededAuthToken(t, st)
	owner, err := authSvc.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bobID, err := authSvc.CreateUser(ctx, "bob", "pw123456", owner[0].RoleID)
	if err != nil {
		t.Fatal(err)
	}
	bobTok, err := authSvc.CreateSession(ctx, bobID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	idgen := func() string { n++; return fmt.Sprintf("%08d", n) }
	cat := catalog.NewService(st.Q(), time.Now, idgen)
	tasteSvc := taste.NewService(st.Q(), cat, time.Now, idgen)
	likesSvc := likes.New(likes.Deps{DB: st.DB(), Catalog: cat, Taste: tasteSvc, Now: time.Now, NewID: idgen})
	tasteSvc.SetLikes(likesSvc)
	srv = NewServer(Deps{
		Auth: authSvc, Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader"),
		Taste: tasteSvc, Likes: likesSvc,
	})
	return srv, &http.Cookie{Name: sessionCookie, Value: tok}, &http.Cookie{Name: sessionCookie, Value: bobTok}
}

func likeOf(t *testing.T, srv *Server, c *http.Cookie, body string) likes.Like {
	t.Helper()
	rec := do(t, srv, c, http.MethodPut, "/api/v1/likes", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /likes = %d %s", rec.Code, rec.Body)
	}
	var l likes.Like
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func getInto(t *testing.T, srv *Server, c *http.Cookie, path string, v any) {
	t.Helper()
	rec := do(t, srv, c, http.MethodGet, path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatal(err)
	}
}

func TestLikesHandlers_RoundTripPerUser(t *testing.T) {
	srv, ann, bob := likesTestServer(t)
	hurt := likeOf(t, srv, ann, `{"kind":"track","libraryId":"1","title":"Hurt","artist":"Cash"}`)
	ros := likeOf(t, srv, ann, `{"kind":"artist","title":"Sigur Rós"}`)

	var page likes.Page
	getInto(t, srv, ann, "/api/v1/likes", &page)
	if len(page.Items) != 1 || page.Items[0].Key != hurt.Key || page.Total != 1 {
		t.Fatalf("ann's list = %+v", page)
	}
	page = likes.Page{}
	getInto(t, srv, bob, "/api/v1/likes?kind=track", &page)
	if page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("bob's list = %+v, want an empty array", page)
	}

	lookup := `{"items":[{"id":"a","kind":"track","libraryId":"1"},{"id":"b","kind":"track","libraryId":"2"}]}`
	rec := do(t, srv, ann, http.MethodPost, "/api/v1/likes/lookup", lookup)
	if want := fmt.Sprintf(`{"liked":{"a":%q}}`, hurt.Key); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("lookup = %d %s, want %s", rec.Code, rec.Body, want)
	}
	rec = do(t, srv, bob, http.MethodPost, "/api/v1/likes/lookup", lookup)
	if strings.TrimSpace(rec.Body.String()) != `{"liked":{}}` {
		t.Fatalf("bob's lookup = %s", rec.Body)
	}

	// Bob can't remove ann's like, and isn't told whether it exists.
	if rec := do(t, srv, bob, http.MethodDelete, "/api/v1/likes/track/"+hurt.Key, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("bob's DELETE = %d", rec.Code)
	}
	var ch likes.Changes
	getInto(t, srv, ann, "/api/v1/likes?since=", &ch)
	if len(ch.Added) != 2 {
		t.Fatalf("ann's feed = %+v", ch)
	}
	for range 2 { // idempotent
		if rec := do(t, srv, ann, http.MethodDelete, "/api/v1/likes/artist/"+url.PathEscape(ros.Key), ""); rec.Code != http.StatusNoContent {
			t.Fatalf("DELETE = %d %s", rec.Code, rec.Body)
		}
	}
	since := ch.Cursor
	ch = likes.Changes{}
	getInto(t, srv, ann, "/api/v1/likes?since="+since, &ch)
	if len(ch.Added) != 0 || len(ch.Removed) != 1 || ch.Removed[0].Key != ros.Key {
		t.Fatalf("after unliking = %+v", ch)
	}
}

func TestLikesHandlers_ThumbsDownRemovesTheLike(t *testing.T) {
	srv, ann, _ := likesTestServer(t)
	likeOf(t, srv, ann, `{"kind":"track","libraryId":"1","title":"Hurt","artist":"Cash"}`)
	rec := do(t, srv, ann, http.MethodPut, "/api/v1/taste/feedback", `{"targetKind":"track","libraryTrackId":"1","title":"Hurt","artist":"Cash"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("feedback = %d %s", rec.Code, rec.Body)
	}
	var page likes.Page
	getInto(t, srv, ann, "/api/v1/likes", &page)
	if len(page.Items) != 0 {
		t.Fatalf("still liked: %+v", page.Items)
	}
}

func TestLikesHandlers_BadRequests(t *testing.T) {
	srv, ann, _ := likesTestServer(t)
	many := bytes.Repeat([]byte(`{"id":"a","kind":"track","libraryId":"1"},`), likes.MaxLookup+1)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPut, "/api/v1/likes", `{`},
		{http.MethodPut, "/api/v1/likes", `{"kind":"track"}`},
		{http.MethodPut, "/api/v1/likes", `{"kind":"song","title":"x"}`},
		{http.MethodDelete, "/api/v1/likes/song/x", ""},
		{http.MethodGet, "/api/v1/likes?kind=song", ""},
		{http.MethodGet, "/api/v1/likes?cursor=x", ""},
		{http.MethodGet, "/api/v1/likes?since=x", ""},
		{http.MethodGet, "/api/v1/likes?since=&kind=track", ""},
		{http.MethodPost, "/api/v1/likes/lookup", `{`},
		{http.MethodPost, "/api/v1/likes/lookup", `{"items":[` + string(bytes.TrimSuffix(many, []byte(","))) + `]}`},
	} {
		if rec := do(t, srv, ann, c.method, c.path, c.body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s %.40s = %d, want 400", c.method, c.path, c.body, rec.Code)
		}
	}
}

func TestLikesHandlers_NeedASessionAndAService(t *testing.T) {
	srv, _, _ := likesTestServer(t)
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/likes"},
		{http.MethodPut, "/api/v1/likes"},
		{http.MethodPost, "/api/v1/likes/lookup"},
		{http.MethodDelete, "/api/v1/likes/track/x"},
	}
	for _, c := range routes {
		if rec := do(t, srv, &http.Cookie{Name: sessionCookie, Value: "bogus"}, c.method, c.path, `{}`); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session = %d", c.method, c.path, rec.Code)
		}
	}
	bare, _, tok := newOwnerServer(t)
	for _, c := range routes {
		if rec := do(t, bare, &http.Cookie{Name: sessionCookie, Value: tok}, c.method, c.path, `{}`); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s without a service = %d", c.method, c.path, rec.Code)
		}
	}
}

func newOwnerServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	srv := newTestServer(t)
	id := mustSetupOwner(t, srv, "owner", "pw123456")
	return srv, id, mustLogin(t, srv, "owner", "pw123456")
}

func TestWSShouldForward_LikesOnlyToTheirUser(t *testing.T) {
	ev := events.Event{Topic: likes.TopicChanged, Payload: likes.Event{TargetUserID: "ann"}}
	if !wsShouldForward(auth.CurrentUser{ID: "ann"}, ev) {
		t.Error("ann must hear about her likes")
	}
	if wsShouldForward(auth.CurrentUser{ID: "bob"}, ev) {
		t.Error("bob must not hear about ann's likes")
	}
	if wsShouldForward(auth.CurrentUser{ID: ""}, events.Event{Topic: likes.TopicChanged, Payload: "junk"}) {
		t.Error("a malformed payload must not be forwarded")
	}
	if !contains(wsTopics, likes.TopicChanged) {
		t.Error("the socket doesn't subscribe to likes")
	}
}

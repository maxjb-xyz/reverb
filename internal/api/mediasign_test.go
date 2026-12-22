package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

type signFixture struct {
	srv    *Server
	st     *store.Store
	auth   *auth.Service
	owner  *http.Cookie
	userID string
	user   *http.Cookie
}

func newSignFixture(t *testing.T) *signFixture {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/sign.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	authSvc, tok := seededAuthToken(t, st)
	ctx := context.Background()
	pol, err := authSvc.GetRegPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	uid, err := authSvc.CreateUser(ctx, "listener", "pw123456", pol.DefaultRoleID)
	if err != nil {
		t.Fatal(err)
	}
	utok, err := authSvc.CreateSession(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	return &signFixture{
		srv: signServer(st, authSvc), st: st, auth: authSvc, userID: uid,
		owner: &http.Cookie{Name: sessionCookie, Value: tok},
		user:  &http.Cookie{Name: sessionCookie, Value: utok},
	}
}

func signServer(st *store.Store, authSvc *auth.Service) *Server {
	return NewServer(Deps{
		Auth: authSvc, Adapters: st.Q(), Library: &fakeLibrary{},
		Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader"),
	})
}

func postSign(srv *Server, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/media/sign", strings.NewReader(body))
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func (f *signFixture) sign(t *testing.T, items string) []string {
	t.Helper()
	rec := postSign(f.srv, f.user, `{"items":[`+items+`]}`)
	if rec.Code != 200 {
		t.Fatalf("sign: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		ExpiresAt int64 `json:"expiresAt"`
		Items     []struct{ Kind, ID, URL string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(time.Unix(out.ExpiresAt, 0)); d < mediaLinkTTL-time.Minute || d > mediaLinkTTL {
		t.Fatalf("expires in %s", d)
	}
	var urls []string
	for _, it := range out.Items {
		urls = append(urls, it.URL)
	}
	return urls
}

func code(srv *Server, target string) int {
	return getStream(srv, nil, http.MethodGet, target).Code
}

func TestSignedLinksWorkWithoutASession(t *testing.T) {
	f := newSignFixture(t)
	urls := f.sign(t, `{"kind":"stream","id":"a b&c","quality":"high"},{"kind":"cover","id":"c1","size":300},{"kind":"stream","id":"t1"}`)
	if len(urls) != 3 || !strings.HasPrefix(urls[0], "/api/v1/stream/") || !strings.HasPrefix(urls[1], "/api/v1/cover/") {
		t.Fatalf("urls = %v", urls)
	}
	for _, u := range urls {
		if c := code(f.srv, u); c != 200 {
			t.Errorf("GET %s = %d", u, c)
		}
		if rec := getStream(f.srv, nil, http.MethodHead, u); rec.Code != 200 {
			t.Errorf("HEAD %s = %d", u, rec.Code)
		}
	}
	rec := getStream(f.srv, nil, http.MethodGet, urls[2], "Range", "bytes=0-3")
	if rec.Code != 206 {
		t.Fatalf("range on a signed link: %d", rec.Code)
	}
	for _, u := range urls[1:] {
		if cc := getStream(f.srv, nil, http.MethodGet, u).Header().Get("Cache-Control"); !strings.Contains(cc, "private") {
			t.Errorf("signed response may be kept by a shared cache: %q", cc)
		}
	}
	// The key is saved, so links outlive a restart.
	if c := code(signServer(f.st, f.auth), urls[2]); c != 200 {
		t.Fatalf("after restart: %d", c)
	}
}

// idLibrary remembers which ids it was asked for.
type idLibrary struct {
	*fakeLibrary
	asked []string
}

func (l *idLibrary) Stream(ctx context.Context, id string, o core.StreamOpts, rng string) (core.StreamHandle, error) {
	l.asked = append(l.asked, id)
	return l.fakeLibrary.Stream(ctx, id, o, rng)
}

func (l *idLibrary) CoverArt(ctx context.Context, id string, size int) (core.CoverArt, error) {
	l.asked = append(l.asked, id)
	return l.fakeLibrary.CoverArt(ctx, id, size)
}

func TestSignedLinksReachTheExactID(t *testing.T) {
	f := newSignFixture(t)
	lib := &idLibrary{fakeLibrary: &fakeLibrary{}}
	f.srv = NewServer(Deps{
		Auth: f.auth, Adapters: f.st.Q(), Library: lib,
		Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader"),
	})
	for _, id := range []string{"a/b", "a%2Fb", "100%", "x;y,z", "../me", "é?#", "a+b c"} {
		for _, kind := range []string{"stream", "cover"} {
			lib.asked = nil
			item, _ := json.Marshal(map[string]string{"kind": kind, "id": id})
			link := f.sign(t, string(item))[0]
			if c := code(f.srv, link); c != 200 || len(lib.asked) != 1 || lib.asked[0] != id {
				t.Errorf("%s %q: %d, library asked for %q", kind, id, c, lib.asked)
			}
		}
	}
}

func TestSignedLinkCannotBeChanged(t *testing.T) {
	f := newSignFixture(t)
	link := f.sign(t, `{"kind":"stream","id":"t1","quality":"low"}`)[0]
	u, _ := url.Parse(link)
	with := func(k, v string) string {
		q := u.Query()
		q.Set(k, v)
		return u.Path + "?" + q.Encode()
	}
	without := func(k string) string {
		q := u.Query()
		q.Del(k)
		return u.Path + "?" + q.Encode()
	}
	for name, target := range map[string]string{
		"other track":     strings.Replace(link, "/t1?", "/t2?", 1),
		"other kind":      strings.Replace(link, "/stream/", "/cover/", 1),
		"other quality":   with("quality", "original"),
		"later expiry":    with("exp", "99999999999"),
		"other session":   with("s", "someone"),
		"extra parameter": link + "&size=1",
		"repeated value":  link + "&quality=high",
		"no quality":      without("quality"),
		"empty signature": with("sig", ""),
		"two signatures":  link + "&sig=x",
		"no signature":    without("sig"),
	} {
		if c := code(f.srv, target); c != 401 {
			t.Errorf("%s: %d, want 401", name, c)
		}
	}
}

func TestSignatureOpensNothingElse(t *testing.T) {
	f := newSignFixture(t)
	u, _ := url.Parse(f.sign(t, `{"kind":"stream","id":"t1"}`)[0])
	for _, p := range []string{"/me", "/settings", "/library/albums", "/library/track/t1/peaks", "/collection", "/playlists"} {
		target := "/api/v1" + p
		if c := code(f.srv, target+"?"+u.RawQuery); c != 401 {
			t.Errorf("%s with a stream's signature: %d", p, c)
		}
		// Even a signature that is right for the path.
		secret, _ := f.srv.signer.key(context.Background(), false)
		q := url.Values{"s": {u.Query().Get("s")}, "exp": {"99999999999"}}
		q.Set("sig", base64.RawURLEncoding.EncodeToString(mediaMAC(secret, target, q)))
		if c := code(f.srv, target+"?"+q.Encode()); c != 401 {
			t.Errorf("%s with its own signature: %d", p, c)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/media/sign?"+u.RawQuery, strings.NewReader(`{"items":[{"kind":"stream","id":"t2"}]}`))
	rec := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Errorf("signing with a signature: %d", rec.Code)
	}
}

func TestSignedLinkExpires(t *testing.T) {
	f := newSignFixture(t)
	link := f.sign(t, `{"kind":"stream","id":"t1"}`)[0]
	f.srv.signer.now = func() time.Time { return time.Now().Add(mediaLinkTTL - time.Minute) }
	if c := code(f.srv, link); c != 200 {
		t.Fatalf("just before expiry: %d", c)
	}
	f.srv.signer.now = func() time.Time { return time.Now().Add(mediaLinkTTL + time.Second) }
	if c := code(f.srv, link); c != 401 {
		t.Fatalf("after expiry: %d", c)
	}
}

func TestSignedLinkDiesWithTheAccount(t *testing.T) {
	f := newSignFixture(t)
	ctx := context.Background()
	link := f.sign(t, `{"kind":"stream","id":"t1"}`)[0]
	if err := f.auth.SetUserDisabled(ctx, f.userID, true); err != nil {
		t.Fatal(err)
	}
	if c := code(f.srv, link); c != 401 {
		t.Fatalf("disabled user: %d", c)
	}
	if err := f.auth.SetUserDisabled(ctx, f.userID, false); err != nil {
		t.Fatal(err)
	}
	// Disabling ended the session, and enabling doesn't bring it back.
	if c := code(f.srv, link); c != 401 {
		t.Fatalf("enabled again: %d", c)
	}
	tok, err := f.auth.CreateSession(ctx, f.userID)
	if err != nil {
		t.Fatal(err)
	}
	f.user = &http.Cookie{Name: sessionCookie, Value: tok}
	link = f.sign(t, `{"kind":"stream","id":"t1"}`)[0]
	if c := code(f.srv, link); c != 200 {
		t.Fatalf("new session: %d", c)
	}
	if err := f.auth.DeleteUser(ctx, f.userID); err != nil {
		t.Fatal(err)
	}
	if c := code(f.srv, link); c != 401 {
		t.Fatalf("deleted user: %d", c)
	}
}

func TestSignedLinkDiesWithItsSession(t *testing.T) {
	ctx := context.Background()
	for name, end := range map[string]func(*signFixture) error{
		"password reset":      func(f *signFixture) error { return f.auth.AdminSetPassword(ctx, f.userID, "newpass123") },
		"sign out everywhere": func(f *signFixture) error { return f.auth.LogoutAll(ctx, f.userID, "") },
		"sign out": func(f *signFixture) error {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
			req.AddCookie(f.user)
			f.srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSignFixture(t)
			link := f.sign(t, `{"kind":"stream","id":"t1"}`)[0]
			if c := code(f.srv, link); c != 200 {
				t.Fatalf("before: %d", c)
			}
			if err := end(f); err != nil {
				t.Fatal(err)
			}
			if c := code(f.srv, link); c != 401 {
				t.Fatalf("after: %d, want 401", c)
			}
		})
	}
}

func TestSignOutEverywhereKeepsTheCallersLinks(t *testing.T) {
	f := newSignFixture(t)
	link := f.sign(t, `{"kind":"stream","id":"t1"}`)[0]
	if err := f.auth.LogoutAll(context.Background(), f.userID, f.user.Value); err != nil {
		t.Fatal(err)
	}
	if c := code(f.srv, link); c != 200 {
		t.Fatalf("link of the session that stays: %d", c)
	}
}

func TestSignMediaRejectsBadRequests(t *testing.T) {
	f := newSignFixture(t)
	if rec := postSign(f.srv, nil, `{"items":[{"kind":"stream","id":"t1"}]}`); rec.Code != 401 {
		t.Fatalf("no session: %d", rec.Code)
	}
	many := strings.TrimSuffix(strings.Repeat(`{"kind":"stream","id":"t"},`, maxSignItems+1), ",")
	for _, items := range []string{
		``, many,
		`{"kind":"stream","id":""}`,
		`{"kind":"playlist","id":"p"}`,
		`{"kind":"stream","id":"t","quality":"best"}`,
		`{"kind":"stream","id":"t","size":3}`,
		`{"kind":"cover","id":"c","quality":"low"}`,
		`{"kind":"cover","id":"c","size":-1}`,
	} {
		if rec := postSign(f.srv, f.user, `{"items":[`+items+`]}`); rec.Code != 400 {
			t.Errorf("%.60s: %d", items, rec.Code)
		}
	}
	if rec := postSign(f.srv, f.user, `nope`); rec.Code != 400 {
		t.Errorf("not JSON: %d", rec.Code)
	}
}

func TestSigningKeyStaysPrivateAndStable(t *testing.T) {
	f := newSignFixture(t)
	// Checking a link must not create a key.
	if c := code(f.srv, "/api/v1/stream/t1?sig=AAAA&exp=99999999999&s=x"); c != 401 {
		t.Fatalf("forged link: %d", c)
	}
	ctx := context.Background()
	if _, err := f.st.Q().GetSetting(ctx, keyMediaSignSecret); err == nil {
		t.Fatal("a forged link created the key")
	}
	f.sign(t, `{"kind":"stream","id":"t1"}`)
	secret, err := f.st.Q().GetSetting(ctx, keyMediaSignSecret)
	if err != nil || len(secret) != 64 {
		t.Fatalf("secret %q %v", secret, err)
	}
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil),
		httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(`{"media_sign_secret":"00","mediaSignSecret":"00"}`)),
	} {
		req.AddCookie(f.owner)
		rec := httptest.NewRecorder()
		f.srv.Handler().ServeHTTP(rec, req)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), secret) || strings.Contains(strings.ToLower(rec.Body.String()), "secret") {
			t.Fatalf("%s /settings: %d %s", req.Method, rec.Code, rec.Body)
		}
	}
	if again, _ := f.st.Q().GetSetting(ctx, keyMediaSignSecret); again != secret {
		t.Fatal("PUT /settings changed the key")
	}
}

// brokenSettings fails reads, the way a locked database would.
type brokenSettings struct {
	AdapterStore
	wrote bool
}

func (b *brokenSettings) GetSetting(context.Context, string) (string, error) {
	return "", errors.New("database is locked")
}
func (b *brokenSettings) UpsertSetting(context.Context, db.UpsertSettingParams) error {
	b.wrote = true
	return nil
}

func TestAReadErrorDoesNotReplaceTheKey(t *testing.T) {
	f := newSignFixture(t)
	b := &brokenSettings{}
	f.srv.signer.store = b
	if rec := postSign(f.srv, f.user, `{"items":[{"kind":"stream","id":"t1"}]}`); rec.Code != 503 || b.wrote {
		t.Fatalf("code %d, wrote %v", rec.Code, b.wrote)
	}
}

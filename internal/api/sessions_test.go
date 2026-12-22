package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/store"
)

// send issues a request after applying mutate.
func send(srv *Server, method, path, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if mutate != nil {
		mutate(req)
	}
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func withBearer(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

func sessionCookieIn(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	return nil
}

type tokenReply struct {
	ID        string `json:"id"`
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
}

// deviceLogin signs in as an app and returns its token.
func deviceLogin(t *testing.T, srv *Server, username, password, name string) string {
	t.Helper()
	rec := send(srv, http.MethodPost, "/api/v1/auth/login",
		`{"username":"`+username+`","password":"`+password+`","device":{"name":"`+name+`","kind":"phone"}}`, nil)
	return tokenFrom(t, rec)
}

func tokenFrom(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
	if c := sessionCookieIn(rec); c != nil {
		t.Fatal("an app sign-in must not set a cookie")
	}
	var out tokenReply
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Token == "" || out.ID == "" {
		t.Fatalf("reply = %s", rec.Body)
	}
	left := time.Until(time.Unix(out.ExpiresAt, 0))
	if left < auth.SessionTTL-time.Minute || left > auth.SessionTTL+time.Minute {
		t.Fatalf("expiresAt is %v away", left)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	return out.Token
}

type sessionList struct {
	Sessions []auth.SessionView `json:"sessions"`
}

func listSessions(t *testing.T, srv *Server, mutate func(*http.Request)) []auth.SessionView {
	t.Helper()
	rec := send(srv, http.MethodGet, "/api/v1/account/sessions", "", mutate)
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	var out sessionList
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Sessions
}

func TestDeviceLoginReturnsToken(t *testing.T) {
	srv := newTestServer(t)
	mustSetupOwner(t, srv, "owner", "pw123456")
	tok := deviceLogin(t, srv, "owner", "pw123456", "My iPhone")
	if rec := send(srv, http.MethodGet, "/api/v1/me", "", withBearer(tok)); rec.Code != http.StatusOK {
		t.Fatalf("me with bearer = %d", rec.Code)
	}
}

func TestDeviceLoginFailures(t *testing.T) {
	srv := newTestServer(t)
	mustSetupOwner(t, srv, "owner", "pw123456")
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"username":"owner","password":"pw123456","device":{}}`, http.StatusBadRequest},
		{`{"username":"owner","password":"pw123456","device":{"name":"  "}}`, http.StatusBadRequest},
		{`{"username":"owner","password":"wrong","device":{"name":"Phone"}}`, http.StatusUnauthorized},
	} {
		rec := send(srv, http.MethodPost, "/api/v1/auth/login", tc.body, nil)
		if rec.Code != tc.want || strings.Contains(rec.Body.String(), "token") {
			t.Errorf("%s = %d %s, want %d and no token", tc.body, rec.Code, rec.Body, tc.want)
		}
	}
}

func TestBrowserSignInNeverExposesToken(t *testing.T) {
	srv := newTestServer(t)
	setup := send(srv, http.MethodPost, "/api/v1/setup/admin", `{"username":"owner","password":"pw123456"}`, nil)
	login := send(srv, http.MethodPost, "/api/v1/auth/login", `{"username":"owner","password":"pw123456","device":null}`, nil)
	for name, rec := range map[string]*httptest.ResponseRecorder{"setup": setup, "login": login} {
		c := sessionCookieIn(rec)
		if rec.Code != http.StatusOK || c == nil {
			t.Fatalf("%s = %d, cookie %v", name, rec.Code, c)
		}
		if c.MaxAge != int(auth.SessionTTL.Seconds()) || !c.HttpOnly {
			t.Errorf("%s cookie = %+v", name, c)
		}
		body := rec.Body.String()
		if strings.Contains(body, c.Value) || strings.Contains(body, "token") {
			t.Errorf("%s body exposes the token: %s", name, body)
		}
	}
}

func TestDeviceSignup(t *testing.T) {
	srv := newTestServer(t)
	mustSetupOwner(t, srv, "owner", "pw123456")
	owner := mustLogin(t, srv, "owner", "pw123456")
	if rec := doPATCH(t, srv, "/api/v1/settings/registration", owner,
		`{"signupEnabled":true,"invitesEnabled":false,"defaultRoleId":"role-user"}`); rec.Code != http.StatusOK {
		t.Fatalf("enable signup = %d", rec.Code)
	}
	// A bad device is refused before the account is made.
	if rec := send(srv, http.MethodPost, "/api/v1/auth/signup",
		`{"username":"bob","password":"pw123456","device":{"name":""}}`, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank device = %d", rec.Code)
	}
	tok := tokenFrom(t, send(srv, http.MethodPost, "/api/v1/auth/signup",
		`{"username":"bob","password":"pw123456","device":{"name":"Bob's iPad","kind":"tablet"}}`, nil))
	list := listSessions(t, srv, withBearer(tok))
	if len(list) != 1 || list[0].DeviceName != "Bob's iPad" || list[0].DeviceKind != "tablet" || !list[0].Current {
		t.Fatalf("sessions = %+v", list)
	}
	// The browser flow is unchanged.
	rec := send(srv, http.MethodPost, "/api/v1/auth/signup", `{"username":"cat","password":"pw123456"}`, nil)
	if rec.Code != http.StatusOK || sessionCookieIn(rec) == nil || strings.Contains(rec.Body.String(), "token") {
		t.Fatalf("browser signup = %d %s", rec.Code, rec.Body)
	}
}

func TestBearerWinsOverCookie(t *testing.T) {
	srv := newTestServer(t)
	mustSetupOwner(t, srv, "owner", "pw123456")
	cookie := mustLogin(t, srv, "owner", "pw123456")
	bearer := deviceLogin(t, srv, "owner", "pw123456", "Phone")
	both := func(tok, scheme string) func(*http.Request) {
		return func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
			r.Header.Set("Authorization", scheme+" "+tok)
		}
	}
	current := func(mutate func(*http.Request)) string {
		for _, s := range listSessions(t, srv, mutate) {
			if s.Current {
				return s.DeviceName
			}
		}
		return "none"
	}
	if got := current(both(bearer, "Bearer")); got != "Phone" {
		t.Fatalf("current = %q, want Phone", got)
	}
	if got := current(both(bearer, "bearer")); got != "Phone" {
		t.Fatalf("lower-case scheme: current = %q, want Phone", got)
	}
	// A dead bearer isn't rescued by the cookie.
	if rec := send(srv, http.MethodGet, "/api/v1/me", "", both("nope", "Bearer")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad bearer with good cookie = %d, want 401", rec.Code)
	}
	// Another scheme, such as a proxy's Basic auth, leaves the cookie in charge.
	if got := current(both("dTpw", "Basic")); got == "Phone" || got == "none" {
		t.Fatalf("basic auth: current = %q", got)
	}

	// Signing out with the bearer leaves the browser signed in.
	rec := send(srv, http.MethodPost, "/api/v1/auth/logout", "", both(bearer, "Bearer"))
	if rec.Code != http.StatusOK || sessionCookieIn(rec) != nil {
		t.Fatalf("logout = %d, cookie %v", rec.Code, sessionCookieIn(rec))
	}
	if rec := doGET(t, srv, "/api/v1/me", cookie); rec.Code != http.StatusOK {
		t.Fatalf("browser session after app logout = %d", rec.Code)
	}
	if rec := send(srv, http.MethodGet, "/api/v1/me", "", withBearer(bearer)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("app session after logout = %d", rec.Code)
	}
}

func TestCSRFWithBearer(t *testing.T) {
	srv := newTestServer(t)
	mustSetupOwner(t, srv, "owner", "pw123456")
	cookie := mustLogin(t, srv, "owner", "pw123456")
	bearer := deviceLogin(t, srv, "owner", "pw123456", "Phone")
	for _, tc := range []struct {
		name           string
		cookie, bearer string
		origin         string
		blocked        bool
	}{
		{"bearer only, app origin", "", bearer, "capacitor://localhost", false},
		{"bearer only, no origin", "", bearer, "", false},
		{"cookie only, foreign origin", cookie, "", "https://evil.example", true},
		{"cookie and bearer, foreign origin", cookie, bearer, "https://evil.example", true},
		{"cookie and empty bearer, foreign origin", cookie, " ", "https://evil.example", true},
		{"cookie only, same origin", cookie, "", "http://example.com", false},
		{"neither, foreign origin", "", "", "https://evil.example", true},
	} {
		rec := send(srv, http.MethodPost, "/api/v1/stats/play-counts", "", func(r *http.Request) {
			if tc.cookie != "" {
				r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tc.cookie})
			}
			if tc.bearer != "" {
				r.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
		})
		if got := rec.Code == http.StatusForbidden; got != tc.blocked {
			t.Errorf("%s = %d, want blocked %v", tc.name, rec.Code, tc.blocked)
		}
	}
}

func TestSessionListAndDelete(t *testing.T) {
	srv := newTestServer(t)
	mustSetupOwner(t, srv, "owner", "pw123456")
	owner := mustLogin(t, srv, "owner", "pw123456")
	phone := deviceLogin(t, srv, "owner", "pw123456", "Phone")
	if rec := doPOST(t, srv, "/api/v1/users", owner,
		`{"username":"bob","password":"pw123456","roleId":"role-user"}`); rec.Code >= 300 {
		t.Fatalf("create bob = %d %s", rec.Code, rec.Body)
	}
	bob := deviceLogin(t, srv, "bob", "pw123456", "Bob's phone")

	if rec := send(srv, http.MethodGet, "/api/v1/account/sessions", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("list signed out = %d", rec.Code)
	}
	if rec := send(srv, http.MethodDelete, "/api/v1/account/sessions/x", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("delete signed out = %d", rec.Code)
	}

	raw := send(srv, http.MethodGet, "/api/v1/account/sessions", "", withBearer(phone)).Body.String()
	for _, secret := range []string{phone, owner, "oken", "ash\"", "Bob"} {
		if strings.Contains(raw, secret) {
			t.Errorf("list contains %q: %s", secret, raw)
		}
	}

	// Setup, browser login, phone.
	list := listSessions(t, srv, withBearer(phone))
	if len(list) != 3 {
		t.Fatalf("owner has %d sessions, want 3", len(list))
	}
	currents, phoneID := 0, ""
	for _, s := range list {
		if s.Current {
			currents++
			phoneID = s.ID
			if s.DeviceName != "Phone" || s.DeviceKind != "phone" {
				t.Errorf("current = %+v", s)
			}
		}
	}
	if currents != 1 {
		t.Fatalf("%d sessions flagged current", currents)
	}

	// Bob can't end the owner's session, and can't tell that it exists.
	if rec := send(srv, http.MethodDelete, "/api/v1/account/sessions/"+phoneID, "", withBearer(bob)); rec.Code != http.StatusNotFound {
		t.Fatalf("bob deleting owner's session = %d, want 404", rec.Code)
	}
	if rec := send(srv, http.MethodGet, "/api/v1/me", "", withBearer(phone)); rec.Code != http.StatusOK {
		t.Fatalf("phone after bob's try = %d", rec.Code)
	}

	// The owner's browser ends the phone, and keeps its own cookie.
	rec := doDELETE(t, srv, "/api/v1/account/sessions/"+phoneID, owner)
	if rec.Code != http.StatusOK || sessionCookieIn(rec) != nil {
		t.Fatalf("delete = %d, cookie %v", rec.Code, sessionCookieIn(rec))
	}
	if rec := send(srv, http.MethodGet, "/api/v1/me", "", withBearer(phone)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("phone after delete = %d, want 401", rec.Code)
	}
	if rec := doDELETE(t, srv, "/api/v1/account/sessions/"+phoneID, owner); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d, want 404", rec.Code)
	}

	// Ending its own session also clears the browser's cookie.
	for _, s := range listSessions(t, srv, func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: owner})
	}) {
		if s.Current {
			rec := doDELETE(t, srv, "/api/v1/account/sessions/"+s.ID, owner)
			if c := sessionCookieIn(rec); rec.Code != http.StatusOK || c == nil || c.MaxAge >= 0 {
				t.Fatalf("delete own = %d, cookie %+v", rec.Code, c)
			}
		}
	}
}

// Changing a password from an app keeps that app and ends everything else.
func TestPasswordChangeFromAppKeepsOnlyTheApp(t *testing.T) {
	srv := newTestServer(t)
	mustSetupOwner(t, srv, "owner", "pw123456")
	browser := mustLogin(t, srv, "owner", "pw123456")
	phone := deviceLogin(t, srv, "owner", "pw123456", "Phone")
	tablet := deviceLogin(t, srv, "owner", "pw123456", "Tablet")
	if rec := send(srv, http.MethodPost, "/api/v1/account/password",
		`{"current":"pw123456","new":"brandnewpw1"}`, withBearer(phone)); rec.Code != http.StatusOK {
		t.Fatalf("change = %d", rec.Code)
	}
	if rec := send(srv, http.MethodGet, "/api/v1/me", "", withBearer(phone)); rec.Code != http.StatusOK {
		t.Errorf("phone = %d, want 200", rec.Code)
	}
	for name, tok := range map[string]string{"browser": browser, "tablet": tablet} {
		if rec := doGET(t, srv, "/api/v1/me", tok); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", name, rec.Code)
		}
	}
}

func TestDisabledUserLosesAppSession(t *testing.T) {
	srv := newTestServer(t)
	mustSetupOwner(t, srv, "owner", "pw123456")
	owner := mustLogin(t, srv, "owner", "pw123456")
	rec := doPOST(t, srv, "/api/v1/users", owner, `{"username":"bob","password":"pw123456","roleId":"role-user"}`)
	var bob struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bob); err != nil || bob.ID == "" {
		t.Fatalf("create bob: %v %s", err, rec.Body)
	}
	tok := deviceLogin(t, srv, "bob", "pw123456", "Phone")
	if rec := doPATCH(t, srv, "/api/v1/users/"+bob.ID, owner, `{"disabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("disable = %d", rec.Code)
	}
	if rec := send(srv, http.MethodGet, "/api/v1/me", "", withBearer(tok)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("disabled user = %d, want 401", rec.Code)
	}
}

func TestRenewalRefreshesCookieOnly(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/renew.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	svc := auth.NewService(st.Q(), func() time.Time { return now })
	ctx := context.Background()
	if err := svc.EnsureSeed(ctx); err != nil {
		t.Fatal(err)
	}
	uid, err := svc.SetupOwner(ctx, "owner", "pw123456")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(Deps{Auth: svc, Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader")})
	browser, _ := svc.CreateSession(ctx, uid)
	app, _ := svc.CreateSession(ctx, uid)

	if c := sessionCookieIn(doGET(t, srv, "/api/v1/me", browser)); c != nil {
		t.Fatalf("fresh session re-sent its cookie: %+v", c)
	}
	now = now.Add(25 * time.Hour)
	c := sessionCookieIn(doGET(t, srv, "/api/v1/me", browser))
	if c == nil || c.Value != browser || c.MaxAge != int(auth.SessionTTL.Seconds()) || !c.HttpOnly {
		t.Fatalf("renewed cookie = %+v", c)
	}
	if c := sessionCookieIn(doGET(t, srv, "/api/v1/me", browser)); c != nil {
		t.Fatal("cookie sent again right after a renewal")
	}
	rec := send(srv, http.MethodGet, "/api/v1/me", "", withBearer(app))
	if rec.Code != http.StatusOK || sessionCookieIn(rec) != nil {
		t.Fatalf("app renewal = %d, cookie %v; want no cookie", rec.Code, sessionCookieIn(rec))
	}
}

func TestBrowserDevice(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36":                   "Chrome on macOS",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0":           "Edge on Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1": "Safari on iPhone",
		"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0":                                                                  "Firefox on Linux",
		"curl/8.5.0": "Unknown device",
	} {
		if got := browserDevice(ua); got.Name != want || got.Kind != "web" {
			t.Errorf("%q = %+v, want %q", ua, got, want)
		}
	}
}

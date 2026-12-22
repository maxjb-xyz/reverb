package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/discord"
	"github.com/maxjb-xyz/reverb/internal/download"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/playback"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/request"
	"github.com/maxjb-xyz/reverb/internal/store"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

type kvSettings struct{ q *db.Queries }

func (k kvSettings) Get(ctx context.Context, key string) (string, error) {
	return k.q.GetSetting(ctx, key)
}
func (k kvSettings) Put(ctx context.Context, key, v string) error {
	return k.q.UpsertSetting(ctx, db.UpsertSettingParams{Key: key, Value: v})
}

type lifecycleEnv struct {
	srv   *Server
	hs    *httptest.Server
	st    *store.Store
	auth  *auth.Service
	bus   *events.Bus
	hub   *playback.Hub
	links *discord.Links
	admin string // the owner's token
	bob   string
	token string // bob's
}

func newLifecycleEnv(t *testing.T, recheck time.Duration) *lifecycleEnv {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/life.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	e := &lifecycleEnv{st: st, bus: events.New(), links: discord.NewLinks(kvSettings{st.Q()}, nil)}
	e.auth, e.admin = seededAuthToken(t, st)
	e.hub = playback.NewHub(playback.NewSettingsStore(st.Q().GetSetting, func(ctx context.Context, k, v string) error {
		return st.Q().SavePlaybackState(ctx, db.SavePlaybackStateParams{Key: k, Value: v})
	}), nil, nil)
	t.Cleanup(e.hub.Wait)
	e.srv = NewServer(Deps{
		Auth: e.auth, Events: e.bus, Playback: e.hub, Adapters: st.Q(),
		Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader"),
	})
	e.srv.wsRecheckEvery = recheck
	e.hs = httptest.NewServer(e.srv.Handler())
	t.Cleanup(e.hs.Close)
	ctx := context.Background()
	if e.bob, err = e.auth.CreateUser(ctx, "bob", "pw123456", "role-user"); err != nil {
		t.Fatal(err)
	}
	if e.token, err = e.auth.CreateSession(ctx, e.bob); err != nil {
		t.Fatal(err)
	}
	return e
}

// waitClosed reads until the server closes c, and returns why it did.
func waitClosed(t *testing.T, c *websocket.Conn) websocket.StatusCode {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		var f wsFrame
		if err := wsjson.Read(ctx, c, &f); err != nil {
			if ctx.Err() != nil {
				t.Fatal("the socket stayed open")
			}
			return websocket.CloseStatus(err)
		}
	}
}

func isSession(f wsFrame) bool { return f.Type == playback.MsgSession }

func TestSocketClosesWhenTheSessionEnds(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *lifecycleEnv){
		"password reset": func(t *testing.T, e *lifecycleEnv) {
			if rec := send(e.srv, http.MethodPost, "/api/v1/users/"+e.bob+"/password", `{"password":"other12345"}`, withBearer(e.admin)); rec.Code != 200 {
				t.Fatal(rec.Code, rec.Body)
			}
		},
		"disabled": func(t *testing.T, e *lifecycleEnv) {
			if rec := doPATCH(t, e.srv, "/api/v1/users/"+e.bob, e.admin, `{"disabled":true}`); rec.Code != 200 {
				t.Fatal(rec.Code, rec.Body)
			}
		},
		"deleted": func(t *testing.T, e *lifecycleEnv) {
			if rec := doDELETE(t, e.srv, "/api/v1/users/"+e.bob, e.admin); rec.Code != 200 {
				t.Fatal(rec.Code, rec.Body)
			}
		},
		"logout": func(t *testing.T, e *lifecycleEnv) {
			if rec := send(e.srv, http.MethodPost, "/api/v1/auth/logout", "", withBearer(e.token)); rec.Code != 200 {
				t.Fatal(rec.Code, rec.Body)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newLifecycleEnv(t, time.Hour) // events only, no periodic check
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			bob := dialDevice(t, ctx, e.hs, e.token, "phone")
			owner := dialDevice(t, ctx, e.hs, e.admin, "desk")
			readUntil(t, ctx, bob, isSession)
			readUntil(t, ctx, owner, isSession)
			end(t, e)
			if code := waitClosed(t, bob); code != websocket.StatusPolicyViolation {
				t.Fatalf("close code = %v, want 1008", code)
			}
			// Everyone else stays connected.
			e.bus.Publish(events.Event{Topic: download.TopicProgress, Payload: core.DownloadEvent{JobID: "j"}})
			readUntil(t, ctx, owner, func(f wsFrame) bool { return f.Type == download.TopicProgress })
		})
	}
}

func TestSocketNoticesAnUnannouncedEnd(t *testing.T) {
	e := newLifecycleEnv(t, 30*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bob := dialDevice(t, ctx, e.hs, e.token, "phone")
	readUntil(t, ctx, bob, isSession)
	// The session runs out; nobody says so.
	if _, err := e.st.DB().Exec(`UPDATE sessions SET expires_at = 1 WHERE user_id = ?`, e.bob); err != nil {
		t.Fatal(err)
	}
	if code := waitClosed(t, bob); code != websocket.StatusPolicyViolation {
		t.Fatalf("close code = %v, want 1008", code)
	}
}

func TestSocketFollowsCapabilities(t *testing.T) {
	e := newLifecycleEnv(t, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bob := dialDevice(t, ctx, e.hs, e.token, "phone")
	readUntil(t, ctx, bob, isSession)
	created := events.Event{Topic: request.TopicCreated, Payload: core.RequestEvent{}}
	marker := func(id string) {
		e.bus.Publish(events.Event{Topic: download.TopicProgress, Payload: core.DownloadEvent{JobID: id}})
	}
	setRole := func(role string) {
		if rec := doPATCH(t, e.srv, "/api/v1/users/"+e.bob, e.admin, `{"roleId":"`+role+`"}`); rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body)
		}
	}

	setRole("role-admin")
	stop := make(chan struct{})
	go func() {
		tk := time.NewTicker(10 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				e.bus.Publish(created)
			}
		}
	}()
	readUntil(t, ctx, bob, func(f wsFrame) bool { return f.Type == request.TopicCreated })
	close(stop)

	setRole("role-user")
	time.Sleep(100 * time.Millisecond) // let the socket pick the change up
	marker("settled")
	readUntil(t, ctx, bob, func(f wsFrame) bool { return f.Type == download.TopicProgress })
	e.bus.Publish(created)
	time.Sleep(50 * time.Millisecond)
	marker("after")
	readUntil(t, ctx, bob, func(f wsFrame) bool {
		if f.Type == request.TopicCreated {
			t.Fatal("request events still reach a user who lost the capability")
		}
		return f.Type == download.TopicProgress
	})
}

// The keys DeleteUser removes are spelled out in SQL, so check them against the
// packages that write them.
func TestDeletedUserLeavesNoSettings(t *testing.T) {
	e := newLifecycleEnv(t, time.Hour)
	ctx := context.Background()
	conn, ok := e.hub.Connect(ctx, e.bob, playback.DeviceInfo{ID: "bot", Name: "bot", Kind: "discord"})
	if !ok {
		t.Fatal("connect")
	}
	conn.Claim(playback.State{Queue: []playback.Track{{Track: core.Track{ID: "t1", Title: "T"}}}, Repeat: "off", Volume: 1})
	e.hub.Flush()
	e.hub.Wait()
	code, _ := e.links.NewCode(e.bob)
	if _, err := e.links.Redeem(ctx, code, "disc-1", "bob#1"); err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		if err := e.st.DB().QueryRow(`SELECT COUNT(*) FROM settings WHERE key LIKE '%'||?1||'%' OR value LIKE '%'||?1||'%'`, e.bob).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 3 {
		t.Fatalf("setup wrote %d rows, want 3", n)
	}
	if rec := doDELETE(t, e.srv, "/api/v1/users/"+e.bob, e.admin); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("the device kept playing")
	}
	e.hub.Flush()
	e.hub.Wait()
	// A save that was already on its way lands late.
	b, _ := json.Marshal(playback.State{})
	if err := e.st.Q().SavePlaybackState(ctx, db.SavePlaybackStateParams{Key: "playback:" + e.bob, Value: string(b)}); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Fatalf("%d settings rows still name bob", n)
	}
}

func TestDisablingStopsADeviceWithoutASession(t *testing.T) {
	e := newLifecycleEnv(t, time.Hour)
	conn, ok := e.hub.Connect(context.Background(), e.bob, playback.DeviceInfo{ID: "bot", Name: "bot", Kind: "discord"})
	if !ok {
		t.Fatal("connect")
	}
	if rec := doPATCH(t, e.srv, "/api/v1/users/"+e.bob, e.admin, `{"disabled":true}`); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("the device kept playing")
	}
}

func TestResetPasswordOfUnknownUserIs404(t *testing.T) {
	e := newLifecycleEnv(t, time.Hour)
	rec := send(e.srv, http.MethodPost, "/api/v1/users/nobody/password", `{"password":"other12345"}`, withBearer(e.admin))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("= %d %s, want 404", rec.Code, rec.Body)
	}
}

// A withdrawn request reaches the people who saw it: managers and the one who asked.
func TestSocketSaysWhenARequestIsCanceled(t *testing.T) {
	e := newLifecycleEnv(t, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bob, boss := dialDevice(t, ctx, e.hs, e.token, "phone"), dialDevice(t, ctx, e.hs, e.admin, "desk")
	readUntil(t, ctx, bob, isSession)
	readUntil(t, ctx, boss, isSession)
	canceled := func(by string) events.Event {
		return events.Event{Topic: request.TopicCanceled, Payload: core.RequestEvent{Request: core.Request{ID: "of-" + by, RequestedBy: by}}}
	}
	e.bus.Publish(canceled("someone"))
	readUntil(t, ctx, boss, func(f wsFrame) bool { return f.Type == request.TopicCanceled })
	e.bus.Publish(canceled(e.bob))
	readUntil(t, ctx, bob, func(f wsFrame) bool {
		if strings.Contains(string(f.Payload), "of-someone") {
			t.Fatal("bob was told about somebody else's request")
		}
		return f.Type == request.TopicCanceled
	})
}

// Everybody sees the look of the server, and nothing else of its settings.
func TestAppearanceIsForEverySignedInUser(t *testing.T) {
	e := newLifecycleEnv(t, time.Hour)
	if rec := send(e.srv, http.MethodPut, "/api/v1/settings", `{"accentColor":"#00ff88","dynamicBackground":false}`, withBearer(e.admin)); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	rec := send(e.srv, http.MethodGet, "/api/v1/settings/appearance", "", withBearer(e.token))
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != 200 || got != `{"accentColor":"#00ff88","dynamicBackground":false}` {
		t.Errorf("appearance = %d %s", rec.Code, got)
	}
	if rec := send(e.srv, http.MethodGet, "/api/v1/settings/appearance", "", nil); rec.Code != 401 {
		t.Errorf("signed out = %d, want 401", rec.Code)
	}
	if rec := send(e.srv, http.MethodGet, "/api/v1/settings", "", withBearer(e.token)); rec.Code != 403 {
		t.Errorf("all settings = %d, want 403", rec.Code)
	}
	if rec := send(e.srv, http.MethodPut, "/api/v1/settings", `{"accentColor":"#000000"}`, withBearer(e.token)); rec.Code != 403 {
		t.Errorf("write = %d, want 403", rec.Code)
	}
}

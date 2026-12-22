package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maxjb-xyz/reverb/internal/store/db"
)

// countingQuerier counts the writes made on behalf of an authenticated request.
type countingQuerier struct {
	*db.Queries
	userTouches, sessionTouches, renewals atomic.Int64
}

func (c *countingQuerier) TouchUserLastSeen(ctx context.Context, id string) error {
	c.userTouches.Add(1)
	return c.Queries.TouchUserLastSeen(ctx, id)
}

func (c *countingQuerier) TouchSession(ctx context.Context, arg db.TouchSessionParams) error {
	c.sessionTouches.Add(1)
	return c.Queries.TouchSession(ctx, arg)
}

func (c *countingQuerier) RenewSession(ctx context.Context, arg db.RenewSessionParams) error {
	c.renewals.Add(1)
	return c.Queries.RenewSession(ctx, arg)
}

// clockedService is a seeded service with a hand-moved clock, one user and
// write counters.
func clockedService(t *testing.T) (s *Service, q *countingQuerier, now *time.Time, uid string) {
	t.Helper()
	_, raw := newTestService(t)
	q = &countingQuerier{Queries: raw}
	at := time.Now()
	now = &at
	s = NewService(q, func() time.Time { return *now })
	uid, err := s.SetupOwner(context.Background(), "owner", "pw123456")
	if err != nil {
		t.Fatal(err)
	}
	return s, q, now, uid
}

func TestAuthenticateThrottlesWrites(t *testing.T) {
	s, q, now, uid := clockedService(t)
	ctx := context.Background()
	tok, err := s.CreateSession(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.ResolveSession(ctx, tok); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if u, se := q.userTouches.Load(), q.sessionTouches.Load(); u != 1 || se != 1 {
		t.Fatalf("50 requests wrote user %d and session %d times, want 1 each", u, se)
	}

	*now = now.Add(touchEvery)
	if _, err := s.ResolveSession(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if u, se := q.userTouches.Load(), q.sessionTouches.Load(); u != 2 || se != 2 {
		t.Fatalf("a minute later: user %d, session %d writes, want 2 each", u, se)
	}
}

func TestTouchThrottleForgetsOldKeysAndSurvivesClockChanges(t *testing.T) {
	var th touchThrottle
	now := time.Now()
	th.claim("a", now)
	if th.claim("a", now) || !th.claim("b", now) {
		t.Fatal("keys must be throttled separately")
	}
	th.claim("c", now.Add(2*touchEvery))
	if len(th.last) != 1 {
		t.Fatalf("%d keys kept, want only the fresh one", len(th.last))
	}
	if !th.claim("c", now.Add(-time.Hour)) {
		t.Fatal("a clock set back must not block writes")
	}
}

func TestSessionRenewsWhileUsed(t *testing.T) {
	s, q, now, uid := clockedService(t)
	ctx := context.Background()
	tok, err := s.CreateSession(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, renewed, err := s.Authenticate(ctx, tok); err != nil || renewed {
		t.Fatalf("fresh session: renewed=%v err=%v, want no renewal", renewed, err)
	}

	// Used every 20 days, it outlives the 30-day TTL.
	for i := 0; i < 4; i++ {
		*now = now.Add(20 * 24 * time.Hour)
		if _, renewed, err := s.Authenticate(ctx, tok); err != nil || !renewed {
			t.Fatalf("use %d: renewed=%v err=%v", i, renewed, err)
		}
	}
	if n := q.renewals.Load(); n != 4 {
		t.Fatalf("renewals = %d, want 4", n)
	}
	list, err := s.ListSessions(ctx, uid, "")
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if list[0].LastUsedAt != now.Unix() || list[0].ExpiresAt != now.Add(sessionTTL).Unix() {
		t.Fatalf("last used %d, expires %d; want %d and %d",
			list[0].LastUsedAt, list[0].ExpiresAt, now.Unix(), now.Add(sessionTTL).Unix())
	}

	// Left alone for longer than the TTL, it ends.
	*now = now.Add(sessionTTL + time.Second)
	if _, err := s.ResolveSession(ctx, tok); err == nil {
		t.Fatal("an unused session must expire")
	}
}

func TestExpiredSessionsAreClearedOnSignIn(t *testing.T) {
	s, q, now, uid := clockedService(t)
	ctx := context.Background()
	tok, err := s.CreateSession(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(sessionTTL + time.Second)
	if list, err := s.ListSessions(ctx, uid, ""); err != nil || len(list) != 0 {
		t.Fatalf("expired session listed: %+v, %v", list, err)
	}
	if _, err := s.CreateSession(ctx, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetSession(ctx, hashToken(tok)); err == nil {
		t.Fatal("expired row still in the table")
	}
}

func TestEndSessionIsOwnerScoped(t *testing.T) {
	s, _, _, uid := clockedService(t)
	ctx := context.Background()
	other, err := s.CreateUser(ctx, "bob", "pw123456", "role-user")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.CreateDeviceSession(ctx, uid, Device{Name: "iPhone", Kind: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	cu, err := s.ResolveSession(ctx, tok)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndSession(ctx, other, cu.SessionID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("ending someone else's session: %v, want ErrSessionNotFound", err)
	}
	if _, err := s.ResolveSession(ctx, tok); err != nil {
		t.Fatalf("session must survive: %v", err)
	}
	if err := s.EndSession(ctx, uid, cu.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSession(ctx, tok); err == nil {
		t.Fatal("ended session still works")
	}
}

func TestNewDevice(t *testing.T) {
	d, err := NewDevice("  Max's\u202e iPhone\n ", " Phone ")
	if err != nil || d.Name != "Max's iPhone" || d.Kind != "phone" {
		t.Fatalf("got %+v, %v", d, err)
	}
	if d, _ := NewDevice(strings.Repeat("é", 200), ""); len([]rune(d.Name)) != maxDeviceName || d.Kind != "app" {
		t.Fatalf("got %+v", d)
	}
	if _, err := NewDevice(" \n", "phone"); !errors.Is(err, ErrDeviceNameRequired) {
		t.Fatalf("blank name: %v", err)
	}
}

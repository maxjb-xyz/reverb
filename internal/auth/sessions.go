package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/maxjb-xyz/reverb/internal/store/db"
)

const (
	// sessionTTL is how long a session lasts without being used. Use extends
	// it, and there is no cap on the total: a phone that plays music every day
	// stays signed in, and the owner can end any session from the list.
	sessionTTL = 30 * 24 * time.Hour
	// renewEvery is how often a session in use gets its full TTL back.
	renewEvery = 24 * time.Hour
	// touchEvery limits the last-seen writes, for each user and each session.
	touchEvery = time.Minute

	maxDeviceName = 64
	maxDeviceKind = 32
)

// SessionTTL is how long a new or renewed session lasts.
const SessionTTL = sessionTTL

var (
	ErrSessionNotFound = errors.New("session not found")
	// ErrSessionEnded means a token no longer works: it is unknown, expired or
	// signed out, or the account is disabled or gone.
	ErrSessionEnded       = errors.New("session ended")
	ErrDeviceNameRequired = errors.New("device name required")
)

// Device says what a session belongs to. Kind is an icon hint: "web",
// "desktop", "phone", "tablet" and so on.
type Device struct {
	Name string
	Kind string
}

// NewDevice cleans up what a client says about itself. A name is required;
// kind falls back to "app".
func NewDevice(name, kind string) (Device, error) {
	d := Device{Name: cleanLabel(name, maxDeviceName), Kind: strings.ToLower(cleanLabel(kind, maxDeviceKind))}
	if d.Name == "" {
		return Device{}, ErrDeviceNameRequired
	}
	if d.Kind == "" {
		d.Kind = "app"
	}
	return d, nil
}

// cleanLabel drops characters that don't print, trims, and cuts to max runes.
func cleanLabel(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max]))
	}
	return s
}

// SessionView is one session as its owner sees it. It never carries the token
// or its hash.
type SessionView struct {
	ID         string `json:"id"`
	DeviceName string `json:"deviceName"`
	DeviceKind string `json:"deviceKind"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt int64  `json:"lastUsedAt"`
	ExpiresAt  int64  `json:"expiresAt"`
	Current    bool   `json:"current"`
}

// CreateSession mints a new session token bound to userID.
func (s *Service) CreateSession(ctx context.Context, userID string) (string, error) {
	tok, _, err := s.CreateDeviceSession(ctx, userID, Device{})
	return tok, err
}

// CreateDeviceSession mints a session token for a device. It also returns when
// the session ends if it is never used.
func (s *Service) CreateDeviceSession(ctx context.Context, userID string, dev Device) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw)
	now := s.now()
	expires := now.Add(sessionTTL)
	if err := s.q.CreateSession(ctx, db.CreateSessionParams{
		ID:         uuid.NewString(),
		TokenHash:  hashToken(tok),
		UserID:     sql.NullString{String: userID, Valid: true},
		CreatedAt:  now.Unix(),
		ExpiresAt:  expires.Unix(),
		LastSeen:   now.Unix(),
		DeviceName: dev.Name,
		DeviceKind: dev.Kind,
	}); err != nil {
		return "", time.Time{}, err
	}
	// Signing in is rare, so it is a good time to clear out dead rows.
	_ = s.q.DeleteExpiredSessions(ctx, now.Unix())
	return tok, expires, nil
}

// ResolveSession validates a session token and returns the current user with
// resolved capabilities. See Authenticate.
func (s *Service) ResolveSession(ctx context.Context, tok string) (CurrentUser, error) {
	cu, _, err := s.Authenticate(ctx, tok)
	return cu, err
}

// Authenticate validates a session token, records that it was used, and
// extends it. renewed is true when this call gave the session its full TTL
// back, so a browser's cookie needs the same.
func (s *Service) Authenticate(ctx context.Context, tok string) (cu CurrentUser, renewed bool, err error) {
	cu, sess, err := s.lookup(ctx, tok)
	if err != nil {
		return CurrentUser{}, false, err
	}
	return cu, s.touch(ctx, cu.ID, sess), nil
}

// Check looks a session up again without counting as use. A long-lived
// connection calls it to learn whether it may stay open, and with which
// capabilities. ErrSessionEnded means it may not.
func (s *Service) Check(ctx context.Context, tok string) (CurrentUser, error) {
	cu, _, err := s.lookup(ctx, tok)
	return cu, err
}

func (s *Service) lookup(ctx context.Context, tok string) (CurrentUser, db.Session, error) {
	if tok == "" {
		return CurrentUser{}, db.Session{}, ErrSessionEnded
	}
	sess, err := s.q.GetSession(ctx, hashToken(tok))
	if errors.Is(err, sql.ErrNoRows) {
		return CurrentUser{}, db.Session{}, ErrSessionEnded
	}
	if err != nil {
		return CurrentUser{}, db.Session{}, err
	}
	if sess.ExpiresAt < s.now().Unix() || !sess.UserID.Valid {
		return CurrentUser{}, db.Session{}, ErrSessionEnded
	}
	u, err := s.q.GetUserByID(ctx, sess.UserID.String)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && u.Disabled == 1) {
		return CurrentUser{}, db.Session{}, ErrSessionEnded
	}
	if err != nil {
		return CurrentUser{}, db.Session{}, err
	}
	caps, roleName, err := s.resolveCaps(ctx, u.RoleID)
	if err != nil {
		return CurrentUser{}, db.Session{}, err
	}
	return CurrentUser{
		ID:        u.ID,
		Username:  u.Username,
		RoleID:    u.RoleID,
		RoleName:  roleName,
		IsOwner:   u.IsOwner == 1,
		CreatedAt: u.CreatedAt,
		Caps:      caps,
		SessionID: sess.ID,
	}, sess, nil
}

// touch records use of a session, at most once per touchEvery, and renews it
// once it is renewEvery old. The writes update rows by id, so a session that
// was ended in the meantime stays ended.
func (s *Service) touch(ctx context.Context, userID string, sess db.Session) (renewed bool) {
	now := s.now()
	// A client that hangs up mustn't cancel a write other requests now skip.
	ctx = context.WithoutCancel(ctx)
	if s.touched.claim("user:"+userID, now) {
		_ = s.q.TouchUserLastSeen(ctx, userID)
	}
	if !s.touched.claim("session:"+sess.ID, now) {
		return false
	}
	expires := now.Add(sessionTTL)
	if expires.Sub(time.Unix(sess.ExpiresAt, 0)) < renewEvery {
		_ = s.q.TouchSession(ctx, db.TouchSessionParams{LastSeen: now.Unix(), ID: sess.ID})
		return false
	}
	return s.q.RenewSession(ctx, db.RenewSessionParams{
		LastSeen: now.Unix(), ExpiresAt: expires.Unix(), ID: sess.ID,
	}) == nil
}

// ListSessions returns a user's live sessions, most recently used first.
// currentID marks the session asking.
func (s *Service) ListSessions(ctx context.Context, userID, currentID string) ([]SessionView, error) {
	rows, err := s.q.ListSessionsForUser(ctx, db.ListSessionsForUserParams{
		UserID:    sql.NullString{String: userID, Valid: true},
		ExpiresAt: s.now().Unix(),
	})
	if err != nil {
		return nil, err
	}
	out := make([]SessionView, 0, len(rows))
	for _, r := range rows {
		out = append(out, SessionView{
			ID:         r.ID,
			DeviceName: r.DeviceName,
			DeviceKind: r.DeviceKind,
			CreatedAt:  r.CreatedAt,
			LastUsedAt: r.LastSeen,
			ExpiresAt:  r.ExpiresAt,
			Current:    r.ID == currentID,
		})
	}
	return out, nil
}

// EndSession signs one of the user's own sessions out. Another user's session
// reads as not found.
func (s *Service) EndSession(ctx context.Context, userID, sessionID string) error {
	n, err := s.q.DeleteSessionForUser(ctx, db.DeleteSessionForUserParams{
		ID:     sessionID,
		UserID: sql.NullString{String: userID, Valid: true},
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrSessionNotFound
	}
	s.changes.announce()
	return nil
}

// SessionLive reports whether a session is still signed in and its account
// enabled. It doesn't count as use.
func (s *Service) SessionLive(ctx context.Context, sessionID string) (bool, error) {
	return s.q.SessionLive(ctx, db.SessionLiveParams{ID: sessionID, ExpiresAt: s.now().Unix()})
}

// AccessChanged returns a channel that closes the next time a session may have
// ended or a user's capabilities may have changed. It says nothing about whose:
// call Check to find out. Take the channel before checking, so that a change in
// between isn't missed.
func (s *Service) AccessChanged() <-chan struct{} { return s.changes.wait() }

// accessChanges wakes every waiter at once.
type accessChanges struct {
	mu sync.Mutex
	ch chan struct{}
}

func (c *accessChanges) wait() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ch == nil {
		c.ch = make(chan struct{})
	}
	return c.ch
}

func (c *accessChanges) announce() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ch != nil {
		close(c.ch)
		c.ch = nil
	}
}

// touchThrottle lets one caller per key through every touchEvery.
type touchThrottle struct {
	mu     sync.Mutex
	last   map[string]time.Time
	lastGC time.Time
}

func (t *touchThrottle) claim(key string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if at, ok := t.last[key]; ok {
		// A negative gap means the clock was set back; don't wait it out.
		if gap := now.Sub(at); gap >= 0 && gap < touchEvery {
			return false
		}
	}
	if t.last == nil {
		t.last = make(map[string]time.Time)
	}
	if now.Sub(t.lastGC) >= touchEvery {
		t.lastGC = now
		for k, at := range t.last {
			if now.Sub(at) >= touchEvery {
				delete(t.last, k)
			}
		}
	}
	t.last[key] = now
	return true
}

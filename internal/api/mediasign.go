package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/maxjb-xyz/reverb/internal/store/db"
	"github.com/maxjb-xyz/reverb/internal/transcode"
)

const (
	keyMediaSignSecret = "media_sign_secret"

	// mediaLinkTTL is how long a signed link works. A player keeps fetching
	// ranges from one link for the whole song, and again when it resumes, so
	// the link must outlast a long mix plus a long pause, or an evening's
	// queue of background downloads. Six hours covers that; after it, the app
	// asks for a new link.
	mediaLinkTTL = 6 * time.Hour

	maxSignItems = 100
)

var errBadSignature = errors.New("bad signature")

// mediaSigner signs links to single streams and covers, for players that can't
// send a cookie or header (AVPlayer, AirPlay, background downloads).
type mediaSigner struct {
	store AdapterStore
	now   func() time.Time

	mu     sync.Mutex
	secret []byte
}

// key returns the server's signing secret. With create it is generated and
// saved the first time; checking a link never writes.
func (m *mediaSigner) key(ctx context.Context, create bool) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secret != nil {
		return m.secret, nil
	}
	if m.store == nil {
		return nil, errors.New("config store unavailable")
	}
	saved, err := m.store.GetSetting(ctx, keyMediaSignSecret)
	// Only a missing row means "make one". Any other error must not replace it.
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		if b, derr := hex.DecodeString(saved); derr == nil && len(b) >= 32 {
			m.secret = b
			return b, nil
		}
	}
	if !create {
		return nil, errBadSignature
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := m.store.UpsertSetting(ctx, db.UpsertSettingParams{Key: keyMediaSignSecret, Value: hex.EncodeToString(b)}); err != nil {
		return nil, err
	}
	m.secret = b
	return b, nil
}

// mediaMAC covers the path and every query parameter except the signature. The
// method is left out so the same link works for GET and HEAD. Encode escapes
// newlines, so the two parts can't run into each other.
func mediaMAC(secret []byte, path string, q url.Values) []byte {
	signed := url.Values{}
	for k, v := range q {
		if k != "sig" {
			signed[k] = v
		}
	}
	h := hmac.New(sha256.New, secret)
	h.Write([]byte("reverb-media-1\n" + signed.Encode() + "\n" + path))
	return h.Sum(nil)
}

// sign returns a link relative to the server's origin.
func (m *mediaSigner) sign(secret []byte, kind, id string, params url.Values, sessionID string, expires time.Time) string {
	params.Set("s", sessionID)
	params.Set("exp", strconv.FormatInt(expires.Unix(), 10))
	base := "/api/v1/" + kind + "/"
	params.Set("sig", base64.RawURLEncoding.EncodeToString(mediaMAC(secret, base+id, params)))
	return base + url.PathEscape(id) + "?" + params.Encode()
}

// verify checks the link in r and returns the session it was made in.
func (m *mediaSigner) verify(r *http.Request) (string, error) {
	q := r.URL.Query()
	got, err := base64.RawURLEncoding.DecodeString(q.Get("sig"))
	if err != nil || len(q["sig"]) != 1 {
		return "", errBadSignature
	}
	secret, err := m.key(r.Context(), false)
	if err != nil {
		return "", err
	}
	if !hmac.Equal(got, mediaMAC(secret, r.URL.Path, q)) {
		return "", errBadSignature
	}
	exp, err := strconv.ParseInt(q.Get("exp"), 10, 64)
	if err != nil || m.now().Unix() >= exp {
		return "", errors.New("link expired")
	}
	return q.Get("s"), nil
}

type signedCtxKey struct{}

// isSigned reports whether the request came in on a signed link.
func isSigned(r *http.Request) bool { return r.Context().Value(signedCtxKey{}) != nil }

// requireAuthOrSignature lets a request in with a session, or with a signed
// link to exactly what it asks for. Mount it on stream and cover only.
func (s *Server) requireAuthOrSignature(next http.Handler) http.Handler {
	withSession := s.requireAuth(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.Query().Has("sig") {
			withSession.ServeHTTP(w, r)
			return
		}
		sessionID, err := s.signer.verify(r)
		live := false
		if err == nil {
			// Looked up every time, so a link dies when its session does:
			// signed out, password reset, account disabled or deleted.
			live, err = s.deps.Auth.SessionLive(r.Context(), sessionID)
		}
		if err != nil || !live {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "link is invalid or has expired"})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), signedCtxKey{}, true)))
	})
}

type signItem struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Quality string `json:"quality,omitempty"`
	Size    int    `json:"size,omitempty"`
}

type signedItem struct {
	signItem
	URL string `json:"url"`
}

// handleSignMedia returns short-lived links for a batch of streams and covers,
// in the order asked for. It doesn't check that the ids exist.
func (s *Server) handleSignMedia(w http.ResponseWriter, r *http.Request) {
	cu, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var body struct {
		Items []signItem `json:"items"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := decode(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	if len(body.Items) == 0 || len(body.Items) > maxSignItems {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "send 1 to " + strconv.Itoa(maxSignItems) + " items"})
		return
	}
	params := make([]url.Values, len(body.Items))
	for i, it := range body.Items {
		p, problem := signParams(it)
		if problem != "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
			return
		}
		params[i] = p
	}
	secret, err := s.signer.key(r.Context(), true)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "could not sign links"})
		return
	}
	expires := s.signer.now().Add(mediaLinkTTL)
	out := make([]signedItem, len(body.Items))
	for i, it := range body.Items {
		out[i] = signedItem{signItem: it, URL: s.signer.sign(secret, it.Kind, it.ID, params[i], cu.SessionID, expires)}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"expiresAt": expires.Unix(),
		"items":     out,
	})
}

// signParams checks an item and returns its query, or what is wrong with it.
func signParams(it signItem) (url.Values, string) {
	p := url.Values{}
	if it.ID == "" {
		return nil, "id is required"
	}
	switch it.Kind {
	case "stream":
		if it.Size != 0 {
			return nil, "size is only for covers"
		}
		if it.Quality != "" {
			if _, ok := transcode.Bitrate(it.Quality); !ok {
				return nil, "quality must be original, high, normal or low"
			}
			p.Set("quality", it.Quality)
		}
	case "cover":
		if it.Quality != "" {
			return nil, "quality is only for streams"
		}
		if it.Size < 0 {
			return nil, "size must not be negative"
		}
		if it.Size > 0 {
			p.Set("size", strconv.Itoa(it.Size))
		}
	default:
		return nil, "kind must be stream or cover"
	}
	return p, ""
}

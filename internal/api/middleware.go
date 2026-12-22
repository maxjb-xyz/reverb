package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/maxjb-xyz/reverb/internal/auth"
)

const sessionCookie = "reverb_session"

type ctxKey int

const userCtxKey ctxKey = iota

// currentUser returns the authenticated user injected by requireAuth.
func currentUser(r *http.Request) (auth.CurrentUser, bool) {
	cu, ok := r.Context().Value(userCtxKey).(auth.CurrentUser)
	return cu, ok
}

// tokenFromRequest returns the session token. A bearer token wins over a
// cookie: an app sends it on purpose, while a cookie may just be lying around.
func (s *Server) tokenFromRequest(r *http.Request) string {
	if t := bearerToken(r); t != "" {
		return t
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		return c.Value
	}
	return ""
}

// bearerToken returns the token in "Authorization: Bearer ...", or "".
func bearerToken(r *http.Request) string {
	scheme, tok, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(tok)
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := s.tokenFromRequest(r)
		cu, renewed, err := s.deps.Auth.Authenticate(r.Context(), tok)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		// The session was just extended, so the browser's cookie must last as long.
		if renewed && bearerToken(r) == "" {
			s.setSessionCookie(w, r, tok)
		}
		ctx := context.WithValue(r.Context(), userCtxKey, cu)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireCapability gates a handler on the current user holding a capability.
// It must be mounted inside the requireAuth group so a CurrentUser is present.
func (s *Server) requireCapability(cap string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cu, ok := currentUser(r)
			if !ok || !cu.Has(cap) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return s.requireCapability(auth.CapAdmin)(next)
}

// cookieSecure reports whether the session cookie should carry the Secure flag,
// based on the real request scheme. Direct TLS or an https-terminating reverse
// proxy (X-Forwarded-Proto: https) → Secure. Plain http (LAN, no TLS) → not Secure,
// otherwise the browser silently drops the cookie and every authed request 401s.
func cookieSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	maxAge := int(auth.SessionTTL.Seconds())
	if token == "" {
		maxAge = -1 // delete the cookie
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   cookieSecure(r),
		MaxAge:   maxAge,
	})
}

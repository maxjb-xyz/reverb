package api

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/maxjb-xyz/reverb/internal/auth"
)

// deviceBody is how an app asks for a token instead of a cookie. It goes in
// the login, signup or setup body as `device`.
type deviceBody struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// loginDevice checks the optional `device` object. It writes a 400 and returns
// ok=false when the object is there but unusable, so call it before anything
// is created. A nil device means a browser: it gets the cookie.
func loginDevice(w http.ResponseWriter, b *deviceBody) (dev *auth.Device, ok bool) {
	if b == nil {
		return nil, true
	}
	d, err := auth.NewDevice(b.Name, b.Kind)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return nil, false
	}
	return &d, true
}

// issueSession signs userID in. An app (dev set) gets its token in the JSON
// and no cookie. A browser gets the cookie, and its token never appears in
// the JSON where page scripts could read it.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, userID string, dev *auth.Device) {
	d := browserDevice(r.UserAgent())
	if dev != nil {
		d = *dev
	}
	tok, expires, err := s.deps.Auth.CreateDeviceSession(r.Context(), userID, d)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session error"})
		return
	}
	if dev != nil {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "id": userID, "token": tok, "expiresAt": expires.Unix(),
		})
		return
	}
	s.setSessionCookie(w, r, tok)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": userID})
}

// handleListSessions handles GET /account/sessions: where the caller is
// signed in.
func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	cu, _ := currentUser(r)
	list, err := s.deps.Auth.ListSessions(r.Context(), cu.ID, cu.SessionID)
	if err != nil {
		log.Printf("list sessions for user %s: %v", cu.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not list sessions"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
}

// handleDeleteSession handles DELETE /account/sessions/{id}. Ending the
// session that asks is the same as signing out.
func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	cu, _ := currentUser(r)
	id := chi.URLParam(r, "id")
	if err := s.deps.Auth.EndSession(r.Context(), cu.ID, id); err != nil {
		if errors.Is(err, auth.ErrSessionNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return
		}
		log.Printf("end session for user %s: %v", cu.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not end session"})
		return
	}
	if id == cu.SessionID && bearerToken(r) == "" {
		s.setSessionCookie(w, r, "")
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// browserDevice names a browser session from its User-Agent, like "Firefox on
// Windows". It is only a label for the owner's session list.
func browserDevice(ua string) auth.Device {
	// Order matters: Edge and Opera also say Chrome, and Chrome also says Safari.
	browser := firstMatch(ua, [][2]string{
		{"Edg", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser/", "Samsung Internet"},
		{"Firefox/", "Firefox"}, {"FxiOS/", "Firefox"},
		{"CriOS/", "Chrome"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"},
	})
	// iPhones also say Mac OS X, and Android also says Linux.
	system := firstMatch(ua, [][2]string{
		{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"},
		{"Windows", "Windows"}, {"Mac OS X", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	})
	name := browser
	switch {
	case browser == "" && system == "":
		name = "Unknown device"
	case browser == "":
		name = system
	case system != "":
		name = browser + " on " + system
	}
	return auth.Device{Name: name, Kind: "web"}
}

func firstMatch(s string, table [][2]string) string {
	for _, m := range table {
		if strings.Contains(s, m[0]) {
			return m[1]
		}
	}
	return ""
}

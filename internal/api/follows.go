package api

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/maxjb-xyz/reverb/internal/follow"
)

// followUser returns the session user, or answers the request itself.
func (s *Server) followUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s.deps.Follow == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "following unavailable"})
		return "", false
	}
	cu, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return "", false
	}
	return cu.ID, true
}

func writeFollowError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, follow.ErrSource):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that source is not set up"})
	case errors.Is(err, follow.ErrUpstream):
		log.Printf("follow: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not look up the artist"})
	default:
		log.Printf("follow: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "something went wrong"})
	}
}

// queryInt reads a number from the query, kept between low and high.
func queryInt(r *http.Request, name string, def, low, high int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return def
	}
	return min(max(n, low), high)
}

// handleListFollowing serves GET /api/v1/following.
func (s *Server) handleListFollowing(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.followUser(w, r)
	if !ok {
		return
	}
	artists, total, err := s.deps.Follow.List(r.Context(), uid, r.URL.Query().Get("q"),
		queryInt(r, "limit", 50, 1, 200), queryInt(r, "offset", 0, 0, 1<<30))
	if err != nil {
		writeFollowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artists": artists, "total": total})
}

// handleFollow serves POST /api/v1/following.
func (s *Server) handleFollow(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.followUser(w, r)
	if !ok {
		return
	}
	var in struct {
		Source     string `json:"source"`
		ExternalID string `json:"externalId"`
	}
	if err := decode(r, &in); err != nil || strings.TrimSpace(in.Source) == "" || strings.TrimSpace(in.ExternalID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "source and externalId are required"})
		return
	}
	a, err := s.deps.Follow.Follow(r.Context(), uid, in.Source, in.ExternalID)
	if err != nil {
		writeFollowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

// handleUnfollow serves DELETE /api/v1/following/{id}.
func (s *Server) handleUnfollow(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.followUser(w, r)
	if !ok {
		return
	}
	if err := s.deps.Follow.Unfollow(r.Context(), uid, chi.URLParam(r, "id")); err != nil {
		writeFollowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, follow.Status{})
}

// handleFollowStatus serves GET /api/v1/following/status.
func (s *Server) handleFollowStatus(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.followUser(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Get("source") == "" || q.Get("externalId") == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "source and externalId are required"})
		return
	}
	st, err := s.deps.Follow.Status(r.Context(), uid, q.Get("source"), q.Get("externalId"), q.Get("name"))
	if err != nil {
		writeFollowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleFollowReleases serves GET /api/v1/following/releases.
func (s *Server) handleFollowReleases(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.followUser(w, r)
	if !ok {
		return
	}
	rels, err := s.deps.Follow.NewReleases(r.Context(), uid, queryInt(r, "limit", 20, 1, 100))
	if err != nil {
		writeFollowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"releases": rels})
}

// handleGetFollowPrefs serves GET /api/v1/following/prefs.
func (s *Server) handleGetFollowPrefs(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.followUser(w, r)
	if !ok {
		return
	}
	p, err := s.deps.Follow.Prefs(r.Context(), uid)
	if err != nil {
		writeFollowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// handlePutFollowPrefs serves PUT /api/v1/following/prefs.
func (s *Server) handlePutFollowPrefs(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.followUser(w, r)
	if !ok {
		return
	}
	var in struct {
		Notify *bool `json:"notify"`
	}
	if err := decode(r, &in); err != nil || in.Notify == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "notify is required"})
		return
	}
	p := follow.Prefs{Notify: *in.Notify}
	if err := s.deps.Follow.SetPrefs(r.Context(), uid, p); err != nil {
		writeFollowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

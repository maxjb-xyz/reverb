package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/likes"
)

var errLikesUnavailable = map[string]string{"error": "liked songs unavailable"}

// handleListLikes serves GET /api/v1/likes: the session user's Liked Songs,
// newest first.
func (s *Server) handleListLikes(w http.ResponseWriter, r *http.Request) {
	cu, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if s.deps.Likes == nil {
		writeJSON(w, http.StatusServiceUnavailable, errLikesUnavailable)
		return
	}
	out, err := s.deps.Likes.List(r.Context(), cu.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tracks": out})
}

// handleLike serves PUT /api/v1/likes: add library songs to Liked Songs.
func (s *Server) handleLike(w http.ResponseWriter, r *http.Request) {
	cu, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if s.deps.Likes == nil {
		writeJSON(w, http.StatusServiceUnavailable, errLikesUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	var in struct {
		Tracks []core.Track `json:"tracks"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if err := s.deps.Likes.Like(r.Context(), cu.ID, in.Tracks); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, likes.ErrInvalid) {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleUnlike serves DELETE /api/v1/likes/{id}, where id is the song's
// library id.
func (s *Server) handleUnlike(w http.ResponseWriter, r *http.Request) {
	cu, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if s.deps.Likes == nil {
		writeJSON(w, http.StatusServiceUnavailable, errLikesUnavailable)
		return
	}
	if err := s.deps.Likes.Unlike(r.Context(), cu.ID, chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleLibraryTracks serves GET /api/v1/library/tracks: a page of every song
// in the library, sorted and filtered, from the local index.
func (s *Server) handleLibraryTracks(w http.ResponseWriter, r *http.Request) {
	if s.deps.LibIndex == nil {
		writeJSON(w, http.StatusServiceUnavailable, errIndexUnavailable)
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	page, err := s.deps.LibIndex.Tracks(r.Context(), libindex.TrackQuery{
		Filter: q.Get("q"), Sort: q.Get("sort"), Desc: q.Get("dir") == "desc", Limit: limit, Offset: offset,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// maxLoudnessIDs caps one loudness request: players ask for what they are
// about to play, not for the library.
const maxLoudnessIDs = 20

// handleLoudness serves GET /api/v1/library/loudness?ids=a,b: how many decibels
// to turn each song up or down. Songs in pending are being measured now.
// Results are keyed by the ids asked for, catalog ids included.
func (s *Server) handleLoudness(w http.ResponseWriter, r *http.Request) {
	asked := map[string][]string{} // library id -> the ids it was asked for as
	ids := []string{}
	for i, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
		if i >= maxLoudnessIDs {
			break
		}
		lib := id
		if isCanonicalID(id) {
			lib = ""
			if s.deps.Resolver != nil {
				if addr, err := s.deps.Resolver.Resolve(r.Context(), id); err == nil && addr.Found {
					lib = addr.BackendID
				}
			}
		}
		if lib == "" {
			continue
		}
		if asked[lib] == nil {
			ids = append(ids, lib)
		}
		asked[lib] = append(asked[lib], id)
	}
	gains, pending := map[string]float64{}, []string{}
	if s.deps.Loudness != nil && len(ids) > 0 {
		known, waiting, err := s.deps.Loudness.Gains(r.Context(), ids)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		for lib, g := range known {
			for _, id := range asked[lib] {
				gains[id] = g
			}
		}
		for _, lib := range waiting {
			pending = append(pending, asked[lib]...)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"gains": gains, "pending": pending})
}

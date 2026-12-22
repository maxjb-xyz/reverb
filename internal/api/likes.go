package api

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/likes"
)

// maxLikesBody caps a likes request; a full lookup is well below it.
const maxLikesBody = 1 << 20

// likesFor returns the session user, or writes the error and returns false.
func (s *Server) likesFor(w http.ResponseWriter, r *http.Request) (userID string, ok bool) {
	if s.deps.Likes == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "likes unavailable"})
		return "", false
	}
	cu, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return "", false
	}
	return cu.ID, true
}

func writeLikesErr(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, likes.ErrInvalid), errors.Is(err, libindex.ErrBadCursor):
		code = http.StatusBadRequest
	case errors.Is(err, libindex.ErrNotIndexed):
		w.Header().Set("Retry-After", "30")
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// handleListLikes serves GET /api/v1/likes. With since (even empty) it is the
// session user's change feed; otherwise a page of one kind, newest first.
func (s *Server) handleListLikes(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.likesFor(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if q.Has("since") {
		if q.Has("kind") || q.Has("cursor") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "since can't be combined with kind or cursor"})
			return
		}
		res, err := s.deps.Likes.Changes(r.Context(), userID, q.Get("since"), limit)
		if err != nil {
			writeLikesErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	kind := q.Get("kind")
	if kind == "" {
		kind = likes.KindTrack
	}
	res, err := s.deps.Likes.List(r.Context(), userID, kind, q.Get("cursor"), limit)
	if err != nil {
		writeLikesErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleLike serves PUT /api/v1/likes. Liking twice is the same as once.
func (s *Server) handleLike(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.likesFor(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxLikesBody)
	var ref likes.Ref
	if err := decode(r, &ref); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	l, err := s.deps.Likes.Like(r.Context(), userID, ref)
	if err != nil {
		writeLikesErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// handleUnlike serves DELETE /api/v1/likes/{kind}/{key}. Only the session
// user's own like can go; removing a missing one is still 204.
func (s *Server) handleUnlike(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.likesFor(w, r)
	if !ok {
		return
	}
	// Artist keys are normalized names and may arrive percent-encoded.
	key, err := url.PathUnescape(chi.URLParam(r, "key"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid key"})
		return
	}
	if err := s.deps.Likes.Unlike(r.Context(), userID, chi.URLParam(r, "kind"), key, r.URL.Query().Get("libraryId")); err != nil {
		writeLikesErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleLookupLikes serves POST /api/v1/likes/lookup: which of these items the
// session user likes.
func (s *Server) handleLookupLikes(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.likesFor(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxLikesBody)
	var in struct {
		Items []likes.LookupItem `json:"items"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(in.Items) > likes.MaxLookup {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "too many items"})
		return
	}
	liked, err := s.deps.Likes.Lookup(r.Context(), userID, in.Items)
	if err != nil {
		writeLikesErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"liked": liked})
}

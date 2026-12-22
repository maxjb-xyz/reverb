package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/playlistshare"
	"github.com/maxjb-xyz/reverb/internal/playlistsync"
)

// playlistNeed is what a route has to be allowed to do with a playlist.
type playlistNeed int

const (
	viewPlaylist   playlistNeed = iota // open, play, copy
	editPlaylist                       // add, remove and reorder songs
	managePlaylist                     // everything else: it is the owner's
)

// allowPlaylist checks the caller against the playlist and answers for the
// handler when it says no. Someone who can't see the playlist gets the same 404
// as for one that doesn't exist. Someone who can see it but not do this gets a
// 403. Admins may do anything, and the handler finds out whether it exists.
//
// Access to a playlist never brings a capability with it: routes that download
// check for that themselves.
func (s *Server) allowPlaylist(w http.ResponseWriter, r *http.Request, id string, need playlistNeed) bool {
	notFound := func() bool {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
		return false
	}
	cu, ok := currentUser(r)
	if !ok || s.shares == nil {
		return notFound()
	}
	if cu.Has(auth.CapAdmin) {
		return true
	}
	a, err := s.shares.Access(r.Context(), id, cu.ID)
	if err != nil || !a.CanView() {
		return notFound()
	}
	if (need == editPlaylist && !a.CanEdit()) || (need == managePlaylist && !a.CanManage()) {
		msg := "only the playlist's owner can do that"
		if need == editPlaylist {
			msg = "you can listen to this playlist but not change it"
		}
		writeJSON(w, http.StatusForbidden, map[string]string{"error": msg})
		return false
	}
	return true
}

// playlistActor is the caller as the playlist service sees them.
func playlistActor(r *http.Request) playlistsync.Actor {
	cu, _ := currentUser(r)
	return playlistsync.Actor{UserID: cu.ID, CanDownload: cu.Has(auth.CapAutoApprove)}
}

// sharingFor says what cu can do with a playlist, in the terms clients use.
// CanEdit and CanManage also count the capability that every playlist change
// needs, so a client can go by them alone.
func sharingFor(cu auth.CurrentUser, a playlistshare.Access) core.PlaylistSharing {
	admin, may := cu.Has(auth.CapAdmin), cu.Has(auth.CapCreatePlaylists)
	return core.PlaylistSharing{
		OwnerID:    a.OwnerID,
		OwnerName:  a.OwnerName,
		Visibility: a.Visibility,
		Role:       a.Role,
		CanEdit:    may && !a.Mirror && (admin || a.CanEdit()),
		CanManage:  may && (admin || a.CanManage()),
	}
}

// writePlaylist answers with a playlist as the caller sees it: whose it is, what
// they may do, and who added which song.
func (s *Server) writePlaylist(w http.ResponseWriter, r *http.Request, status int, det core.SyncedPlaylistDetail) {
	if s.shares != nil {
		cu, _ := currentUser(r)
		if a, err := s.shares.Access(r.Context(), det.ID, cu.ID); err == nil {
			det.PlaylistSharing = sharingFor(cu, a)
		}
		if err := s.shares.NameAdders(r.Context(), det.Tracks); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load the playlist"})
			return
		}
	}
	writeJSON(w, status, det)
}

// announcePlaylist tells connected people that a playlist they can see changed.
func (s *Server) announcePlaylist(r *http.Request, id, change string) {
	if s.shares != nil {
		s.shares.Changed(r.Context(), id, change)
	}
}

func (s *Server) handleGetPlaylistSharing(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !s.allowPlaylist(w, r, id, managePlaylist) {
		return
	}
	s.writeSharing(w, r, id)
}

func (s *Server) writeSharing(w http.ResponseWriter, r *http.Request, id string) {
	sh, err := s.shares.Get(r.Context(), id)
	switch {
	case errors.Is(err, playlistshare.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load sharing"})
	default:
		writeJSON(w, http.StatusOK, sh)
	}
}

// handlePutPlaylistSharing replaces who a playlist is shared with. Sending
// neither everyone nor members makes it private.
func (s *Server) handlePutPlaylistSharing(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !s.allowPlaylist(w, r, id, managePlaylist) {
		return
	}
	var body playlistshare.Sharing
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := decode(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	switch err := s.shares.Set(r.Context(), id, body); {
	case errors.Is(err, playlistshare.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
	case errors.Is(err, playlistshare.ErrBadMembers):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, playlistshare.ErrMirror):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not change sharing"})
	default:
		s.writeSharing(w, r, id)
	}
}

func (s *Server) handleLeavePlaylist(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !s.allowPlaylist(w, r, id, viewPlaylist) {
		return
	}
	cu, _ := currentUser(r)
	switch err := s.shares.Leave(r.Context(), id, cu.ID); {
	case errors.Is(err, playlistshare.ErrNotMember):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not leave the playlist"})
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// handleCopyPlaylist gives the caller their own copy.
func (s *Server) handleCopyPlaylist(w http.ResponseWriter, r *http.Request) {
	svc := s.sync()
	if svc == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "playlist service unavailable"})
		return
	}
	id := chi.URLParam(r, "id")
	if !s.allowPlaylist(w, r, id, viewPlaylist) {
		return
	}
	det, err := svc.Copy(r.Context(), playlistActor(r), id)
	if errors.Is(err, playlistsync.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "playlist not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not copy the playlist"})
		return
	}
	s.fillReplayGain(r.Context(), detailTracks(det.Tracks))
	s.announcePlaylist(r, det.ID, playlistshare.ChangeDetails)
	s.writePlaylist(w, r, http.StatusCreated, det)
}

// handlePeople lists who the caller can share a playlist with. It gives any user
// who may have playlists the names of the others, which nothing else does, so it
// says no more than that: no role, no activity, and no disabled accounts.
func (s *Server) handlePeople(w http.ResponseWriter, r *http.Request) {
	if s.shares == nil {
		writeJSON(w, http.StatusOK, []core.PersonRef{})
		return
	}
	cu, _ := currentUser(r)
	people, err := s.shares.People(r.Context(), cu.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not list people"})
		return
	}
	writeJSON(w, http.StatusOK, people)
}

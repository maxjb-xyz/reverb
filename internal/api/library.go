package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/libindex"
	"github.com/maxjb-xyz/reverb/internal/library"
)

// optional browse interfaces (implemented by the subsonic adapter).
type artistBrowser interface {
	GetArtistsBrowse(ctx context.Context) ([]core.Artist, error)
}
type albumBrowser interface {
	GetAlbumsBrowse(ctx context.Context, listType string, size int) ([]core.Album, error)
}

// libraryReady returns the active library adapter, or writes a 503 and returns
// (nil, false) when none is configured. Callers use the returned adapter for the
// whole request so a concurrent reload can't swap it out mid-handler.
func (s *Server) libraryReady(w http.ResponseWriter) (library.LibraryAdapter, bool) {
	lib := s.library()
	if lib == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no library configured"})
		return nil, false
	}
	return lib, true
}

func (s *Server) handleLibrarySearch(w http.ResponseWriter, r *http.Request) {
	lib, ok := s.libraryReady(w)
	if !ok {
		return
	}
	q := r.URL.Query().Get("q")
	var types []core.EntityType
	switch r.URL.Query().Get("type") {
	case "track":
		types = []core.EntityType{core.EntityTrack}
	case "album":
		types = []core.EntityType{core.EntityAlbum}
	case "artist":
		types = []core.EntityType{core.EntityArtist}
	default:
		types = []core.EntityType{core.EntityTrack, core.EntityAlbum, core.EntityArtist}
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	res, err := s.searchLibrary(r.Context(), lib, q, types, min(max(limit, 0), libindex.MaxSearchLimit), max(offset, 0))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// searchLibrary answers from the local index, and asks the library itself when
// the index can't: it isn't built, it failed, or it found nothing (a file the
// index hasn't seen yet). While the index is known to be behind, right after a
// download, the library goes first and the index is the fallback.
func (s *Server) searchLibrary(ctx context.Context, lib library.LibraryAdapter, q string, types []core.EntityType, limit, offset int) (core.SearchResults, error) {
	idx := s.deps.LibIndex
	fromIndex := func() (core.SearchResults, bool) {
		if idx == nil {
			return core.SearchResults{}, false
		}
		res, ok, err := idx.Search(ctx, q, types, limit, offset)
		if err != nil {
			if ctx.Err() == nil { // not just the user typing on
				log.Printf("library search: index: %v", err)
			}
			return res, false
		}
		return res, ok
	}
	stale := idx != nil && idx.Stale()
	var indexed core.SearchResults
	answered := false
	if !stale {
		indexed, answered = fromIndex()
		// An empty later page is just the end of the results.
		if answered && (offset > 0 || len(indexed.Tracks)+len(indexed.Albums)+len(indexed.Artists) > 0) {
			return indexed, nil
		}
	}
	res, err := searchAdapter(ctx, lib, q, types, limit, offset)
	if err == nil {
		return res, nil
	}
	if stale {
		indexed, answered = fromIndex()
	}
	if answered {
		return indexed, nil
	}
	return res, err
}

func searchAdapter(ctx context.Context, lib library.LibraryAdapter, q string, types []core.EntityType, limit, offset int) (core.SearchResults, error) {
	if limit == 0 && offset == 0 {
		return lib.Search(ctx, q, types)
	}
	if limit == 0 {
		limit = libindex.DefaultSearchLimit
	}
	if p, ok := lib.(library.PagedSearcher); ok {
		return p.SearchPage(ctx, q, types, limit, offset)
	}
	res, err := lib.Search(ctx, q, types)
	res.Tracks = pageOf(res.Tracks, limit, offset)
	res.Albums = pageOf(res.Albums, limit, offset)
	res.Artists = pageOf(res.Artists, limit, offset)
	return res, err
}

func pageOf[T any](list []T, limit, offset int) []T {
	offset = min(offset, len(list))
	return list[offset:min(offset+limit, len(list))]
}

// handleLibraryChanges serves GET /api/v1/library/changes?since=&limit=: the
// library as a feed of changes, for clients that keep a copy.
func (s *Server) handleLibraryChanges(w http.ResponseWriter, r *http.Request) {
	if s.deps.LibIndex == nil {
		writeJSON(w, http.StatusServiceUnavailable, errIndexUnavailable)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := s.deps.LibIndex.Changes(r.Context(), r.URL.Query().Get("since"), limit)
	switch {
	case errors.Is(err, libindex.ErrBadCursor):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, libindex.ErrNotIndexed):
		w.Header().Set("Retry-After", "30")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, res)
	}
}

// fillReplayGain adds loudness data to library tracks that were not built from
// the index. Best effort: a track without it still plays.
func (s *Server) fillReplayGain(ctx context.Context, tracks []*core.Track) {
	if s.deps.LibIndex == nil || len(tracks) == 0 {
		return
	}
	if err := s.deps.LibIndex.FillReplayGain(ctx, tracks); err != nil {
		log.Printf("replay gain: %v", err)
	}
}

func detailTracks(list []core.AlbumDetailTrack) []*core.Track {
	out := make([]*core.Track, len(list))
	for i := range list {
		out[i] = list[i].LibraryTrack
	}
	return out
}

func (s *Server) handleLibraryArtist(w http.ResponseWriter, r *http.Request) {
	lib, ok := s.libraryReady(w)
	if !ok {
		return
	}
	ar, err := lib.GetArtist(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, ar)
}

func (s *Server) handleLibraryAlbum(w http.ResponseWriter, r *http.Request) {
	lib, ok := s.libraryReady(w)
	if !ok {
		return
	}
	al, err := lib.GetAlbum(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, al)
}

func (s *Server) handleLibraryArtists(w http.ResponseWriter, r *http.Request) {
	if wantsBrowse(r.URL.Query(), "offset") {
		s.browseArtists(w, r)
		return
	}
	lib, ready := s.libraryReady(w)
	if !ready {
		return
	}
	br, ok := lib.(artistBrowser)
	if !ok {
		writeJSON(w, http.StatusOK, []core.Artist{})
		return
	}
	arts, err := br.GetArtistsBrowse(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set(headerTotal, strconv.Itoa(len(arts)))
	writeJSON(w, http.StatusOK, arts)
}

// handleLibraryAlbums serves GET /api/v1/library/albums. With type (and size,
// offset) it is the library server's own list, which includes orders only that
// server knows, such as recently played. With any of sort, q, genre and so on
// it pages the whole library.
func (s *Server) handleLibraryAlbums(w http.ResponseWriter, r *http.Request) {
	if wantsBrowse(r.URL.Query()) {
		s.browseAlbums(w, r)
		return
	}
	lib, ready := s.libraryReady(w)
	if !ready {
		return
	}
	br, ok := lib.(albumBrowser)
	if !ok {
		writeJSON(w, http.StatusOK, []core.Album{})
		return
	}
	listType := r.URL.Query().Get("type")
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	var albs []core.Album
	var err error
	if pager, ok := lib.(library.AlbumPager); ok && offset > 0 {
		albs, err = pager.GetAlbumsPage(r.Context(), library.AlbumPage{Order: listType, Limit: size, Offset: offset})
	} else {
		albs, err = br.GetAlbumsBrowse(r.Context(), listType, size)
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, albs)
}

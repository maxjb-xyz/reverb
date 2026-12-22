package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/maxjb-xyz/reverb/internal/core"
	"github.com/maxjb-xyz/reverb/internal/library"
	"github.com/maxjb-xyz/reverb/internal/transcode"
)

// qualityHeader tells the client which quality it was sent.
const qualityHeader = "X-Reverb-Quality"

// isCanonicalID reports whether id carries a catalog-entity prefix. Only these
// ids may be passed to the resolver; raw backend ids must never reach it.
func isCanonicalID(id string) bool {
	return strings.HasPrefix(id, "trk_") ||
		strings.HasPrefix(id, "alb_") ||
		strings.HasPrefix(id, "art_")
}

// pathParam returns a path parameter as the client meant it. The router leaves
// it percent-encoded when the path has an escaped slash or the like, and
// decodes it otherwise.
func pathParam(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	v := chi.URLParam(r, name)
	if r.URL.RawPath == "" {
		return v, true
	}
	v, err := url.PathUnescape(v)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid " + name})
		return "", false
	}
	return v, true
}

// handleStream proxies an audio stream from the library adapter, forwarding the
// inbound Range header upstream and copying back the status, Content-Type,
// Content-Length, Accept-Ranges, and Content-Range. Subsonic credentials never
// reach the browser.
//
// For canonical ids (trk_/alb_/art_) the resolver is consulted first to obtain
// the current backend track id; raw backend ids pass through directly.
//
// ?quality= other than original serves a cached AAC copy when one can be made.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	lib, ok := s.libraryReady(w)
	if !ok {
		return
	}
	id, ok := pathParam(w, r, "id")
	if !ok {
		return
	}
	if isCanonicalID(id) {
		if s.deps.Resolver == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		addr, err := s.deps.Resolver.Resolve(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		if !addr.Found || addr.BackendID == "" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		id = addr.BackendID
	}
	quality := r.URL.Query().Get("quality")
	if quality == "" {
		quality = transcode.Original
	}
	kbps, ok := transcode.Bitrate(quality)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "quality must be original, high, normal or low"})
		return
	}
	if kbps > 0 && s.serveTranscode(w, r, lib, id, quality, kbps) {
		return
	}
	rangeHeader := r.Header.Get("Range")
	if kbps > 0 && r.Header.Get("If-Range") != "" {
		// The client is resuming a transcode it got earlier. These are not the
		// same bytes, so send the whole file.
		rangeHeader = ""
	}
	s.serveStream(w, r, lib, id, rangeHeader)
}

// serveTranscode sends a converted copy of the track. It returns false, having
// written nothing, when the original should be sent instead.
func (s *Server) serveTranscode(w http.ResponseWriter, r *http.Request, lib library.LibraryAdapter, id, quality string, kbps int) bool {
	describer, ok := lib.(library.SourceDescriber)
	if s.deps.Transcode == nil || !ok {
		return false
	}
	file, err := describer.SourceFile(r.Context(), id)
	if err != nil {
		// Not a reason to send the original: if an earlier request got a
		// transcode, the player would join two different files.
		writeLibraryError(w, err)
		return true
	}
	if transcode.AlreadySmall(file.Suffix, file.BitRate, kbps) {
		return false
	}
	f, etag, err := s.deps.Transcode.Get(r.Context(), transcode.Source{
		ID:      id,
		Version: file.Version,
		Path:    file.Path,
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			h, err := lib.Stream(ctx, id, core.StreamOpts{Format: "raw"}, "")
			if err != nil {
				return nil, withoutURL(err) // it ends up in the log
			}
			return h.Body, nil
		},
	}, kbps)
	if err != nil {
		return r.Context().Err() != nil // the client left: nobody to answer
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", transcode.ContentType)
	h.Set("ETag", etag)
	// The URL outlives changes to the file, so a stored copy must be checked.
	h.Set("Cache-Control", "private, no-cache")
	h.Set(qualityHeader, quality)
	http.ServeContent(w, r, "", time.Time{}, f)
	return true
}

func writeLibraryError(w http.ResponseWriter, err error) {
	if errors.Is(err, core.ErrLibraryItemNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusBadGateway, map[string]string{"error": withoutURL(err).Error()})
}

// withoutURL drops the address from a failed request's error: it carries the
// library server's login token.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// handleCover proxies cover art from the library adapter.
//
// For canonical ids (trk_/alb_/art_) the resolver is consulted first to obtain
// the current backend cover art id; raw backend ids pass through directly.
func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	lib, ok := s.libraryReady(w)
	if !ok {
		return
	}
	id, ok := pathParam(w, r, "id")
	if !ok {
		return
	}
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	if isCanonicalID(id) {
		if s.deps.Resolver == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		addr, err := s.deps.Resolver.Resolve(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		if !addr.Found || addr.CoverArtID == "" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		id = addr.CoverArtID
	}
	s.serveCover(w, r, lib, id, size)
}

// serveStream is the shared adapter-calling body for handleStream and its
// canonical-id resolution path. It threads the Range header and copies back
// all relevant response headers.
func (s *Server) serveStream(w http.ResponseWriter, r *http.Request, lib library.LibraryAdapter, backendID, rangeHeader string) {
	handle, err := lib.Stream(r.Context(), backendID, core.StreamOpts{}, rangeHeader)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	defer handle.Body.Close()

	h := w.Header()
	h.Set(qualityHeader, transcode.Original)
	if isSigned(r) {
		h.Set("Cache-Control", "private")
	}
	if handle.ContentType != "" {
		h.Set("Content-Type", handle.ContentType)
	}
	if handle.AcceptRanges != "" {
		h.Set("Accept-Ranges", handle.AcceptRanges)
	}
	if handle.ContentRange != "" {
		h.Set("Content-Range", handle.ContentRange)
	}
	if handle.ContentLength > 0 {
		h.Set("Content-Length", strconv.FormatInt(handle.ContentLength, 10))
	}
	status := handle.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = io.Copy(w, handle.Body)
}

// serveCover is the shared adapter-calling body for handleCover and its
// canonical-id resolution path. Cache-Control is set after the adapter call
// (consistent with the original handler's placement). It is private: covers need
// a login, so a shared cache must not keep them. The ETag is a hash of the
// image, so a stale copy costs a 304 instead of the whole picture.
func (s *Server) serveCover(w http.ResponseWriter, r *http.Request, lib library.LibraryAdapter, backendID string, size int) {
	cover, err := lib.CoverArt(r.Context(), backendID, size)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	defer cover.Body.Close()
	if cover.ContentType != "" {
		w.Header().Set("Content-Type", cover.ContentType)
	}
	img, err := io.ReadAll(io.LimitReader(cover.Body, maxHashedCover+1))
	if err != nil {
		w.Header().Del("Content-Type")
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not read cover"})
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	if len(img) > maxHashedCover {
		// Too big to hold in memory: pass it through without an ETag.
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, io.MultiReader(bytes.NewReader(img), cover.Body))
		return
	}
	sum := sha256.Sum256(img)
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	// ServeContent answers If-None-Match with a 304.
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(img))
}

// maxHashedCover is the largest cover buffered to compute its ETag.
const maxHashedCover = 16 << 20

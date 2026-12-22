package api

import (
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

// spaHandler serves the frontend. In dev it proxies to Vite; in prod it serves
// the embedded build (wired in Task 11 via setEmbeddedFS).
func (s *Server) spaHandler() http.Handler {
	if s.deps.Dev {
		target, _ := url.Parse("http://localhost:5173")
		return httputil.NewSingleHostReverseProxy(target)
	}
	return s.embeddedSPA()
}

// serveSPA serves a built frontend with history-API fallback: a path that isn't
// a file gets index.html. Vite puts a content hash in every name under
// /assets, so those files can be cached for good. Everything else, index.html
// above all, must be checked again or an upgrade would never show up.
func serveSPA(dist fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(dist))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		fi, err := fs.Stat(dist, name)
		if err != nil || fi.IsDir() {
			w.Header().Set("Cache-Control", "no-cache")
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			fileServer.ServeHTTP(w, r2)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	})
}

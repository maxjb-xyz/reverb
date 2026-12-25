package api

import (
	"io/fs"
	"net/http"
	"strings"
)

// spaHandler serves a built single-page app: real files as they are, and
// index.html for every other path so client-side routes load.
func spaHandler(root fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := fs.Stat(root, strings.TrimPrefix(r.URL.Path, "/"))
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			// Asset names carry a content hash, so a missing one belongs to another
			// build: index.html in its place would be run as a script.
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			fileServer.ServeHTTP(w, r)
			return
		}
		// Checked on every load, so an update shows up at once (sw.js included).
		w.Header().Set("Cache-Control", "no-cache")
		if err != nil {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		fileServer.ServeHTTP(w, r)
	})
}

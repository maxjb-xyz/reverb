package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5/middleware"
)

// compressTypes are the text responses worth gzipping. Audio, images and
// text/event-stream are left out on purpose: the first two are already
// compressed, and SSE has to reach the client event by event.
var compressTypes = []string{
	"application/json",
	"application/yaml",
	"application/manifest+json",
	"application/javascript",
	"text/javascript",
	"text/css",
	"text/html",
	"text/plain",
}

// compress gzips text responses. Requests where compression can't help or
// would break the answer skip the wrapper entirely: byte ranges (offsets refer
// to the plain bytes), protocol upgrades (WebSocket) and audio streams (which
// would hold a gzip writer for the whole song).
func compress(next http.Handler) http.Handler {
	gz := middleware.Compress(5, compressTypes...)(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" || r.Header.Get("Upgrade") != "" ||
			strings.HasPrefix(r.URL.Path, "/api/v1/stream/") ||
			!strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		gz.ServeHTTP(w, r)
	})
}

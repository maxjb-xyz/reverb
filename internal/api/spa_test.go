package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAHandler(t *testing.T) {
	h := spaHandler(fstest.MapFS{
		"index.html":       {Data: []byte("<title>app</title>")},
		"sw.js":            {Data: []byte("// worker")},
		"assets/app-1a.js": {Data: []byte("run()")},
	})
	for _, tc := range []struct {
		path, body, cache string
		status            int
	}{
		{"/", "<title>app</title>", "no-cache", 200},
		{"/album/library/x", "<title>app</title>", "no-cache", 200},
		{"/sw.js", "// worker", "no-cache", 200},
		{"/assets/app-1a.js", "run()", "public, max-age=31536000, immutable", 200},
		{"/assets/app-old.js", "404", "", 404},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || w.Header().Get("Cache-Control") != tc.cache {
			t.Errorf("%s: status %d, cache %q, body %q", tc.path, w.Code, w.Header().Get("Cache-Control"), w.Body.String())
		}
	}
}

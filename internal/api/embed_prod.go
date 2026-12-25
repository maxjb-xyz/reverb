//go:build prod

package api

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var distFS embed.FS

// embeddedSPA serves the built React app with history-API fallback.
func (s *Server) embeddedSPA() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	return spaHandler(sub)
}

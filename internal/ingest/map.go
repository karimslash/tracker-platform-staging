package ingest

import (
	_ "embed"
	"net/http"
)

// The map page is one static file. The service serves it from here, and the same file is
// published as a static site on GitHub Pages, so the page and the API fail independently:
// the page still loads when the API is asleep, and the API still answers when the page is
// served from somewhere else. Two homes, one source.
//
//go:embed web/index.html
var mapPageHTML []byte

// mapPage serves the embedded page. The token is checked here as well as by the API, so a
// reader who is not allowed in does not even get the page.
func (s *Server) mapPage(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		http.Error(w, "unauthorized: this page needs ?token=…", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(mapPageHTML); err != nil {
		s.Log.Error("map render", "err", err)
	}
}

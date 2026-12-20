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

// mapPage serves the embedded page. Two ways in, and only two: the API token, for a link
// handed to someone outside the app, or a signed-in session, for the map view inside the
// panel. A signed-in person therefore never needs a token in a URL to see their own map.
func (s *Server) mapPage(w http.ResponseWriter, r *http.Request) {
	u := s.sessionUser(r)
	if !s.authorized(r) && u == nil {
		http.Error(w, "unauthorized: this page needs ?token=… or a signed-in session", http.StatusUnauthorized)
		return
	}
	// A signed-in visitor can only open the page for a device they are allowed to see. Without
	// this, the page rendered for a device outside their scope and said "no positions from
	// karim-phone yet" - which is a real vehicle's name handed to someone scoped away from it.
	// The owner's token links are untouched: a token is not scoped, it is the owner.
	if u != nil && !s.authorized(r) {
		if want := r.URL.Query().Get("device"); want != "" {
			d, ok := s.Reg.Get(want)
			if !ok || !visibleDevice(u, d) {
				http.Error(w, "device not found", http.StatusNotFound)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(mapPageHTML); err != nil {
		s.Log.Error("map render", "err", err)
	}
}

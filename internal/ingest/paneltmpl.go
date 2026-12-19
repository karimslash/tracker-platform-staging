package ingest

import (
	_ "embed"
	"net/http"
)

// The panel is a plain page with no framework: it logs in, shows the devices this person is
// allowed to see, and hides every control their role does not carry. The server checks each
// action again - the page hiding a button is convenience, never the permission.
//
//go:embed web/panel.html
var panelHTML []byte

func (s *Server) panelPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	if _, err := w.Write(panelHTML); err != nil {
		s.Log.Error("panel render", "err", err)
	}
}

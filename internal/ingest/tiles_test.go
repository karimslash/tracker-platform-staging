package ingest

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newTileServer(t *testing.T, ups ...TileUpstream) (*Server, http.Handler) {
	t.Helper()
	s := &Server{
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		Token:         "secret-token",
		TileUpstreams: ups,
	}
	return s, s.Handler()
}

func upstream(t *testing.T, status int, body string, hits *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			atomic.AddInt32(hits, 1)
		}
		if ua := r.Header.Get("User-Agent"); ua == "" {
			t.Errorf("upstream fetch had no User-Agent, which tile hosts refuse")
		}
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func staticURL(base string) func(z, x, y int) string {
	return func(z, x, y int) string { return fmt.Sprintf("%s/%d/%d/%d.png", base, z, x, y) }
}

// The proxy exists so the browser only ever talks to one host. It must serve the bytes, say
// they may be cached, and fetch each tile once.
func TestTileProxyServesAndCaches(t *testing.T) {
	var hits int32
	up := upstream(t, http.StatusOK, "PNGDATA", &hits)
	defer up.Close()
	_, h := newTileServer(t, TileUpstream{Name: "test", URL: staticURL(up.URL)})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tiles/12/2413/1569.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Body.String(); got != "PNGDATA" {
		t.Fatalf("body = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/") {
		t.Fatalf("content type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("cache-control = %q, want a long immutable cache", cc)
	}
	if src := rec.Header().Get("X-Tile-Source"); src != "test" {
		t.Fatalf("source = %q", src)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tiles/12/2413/1569.png", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "PNGDATA" {
		t.Fatalf("second request = %d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Tile-Cache"); got != "hit" {
		t.Fatalf("second request was not served from cache (X-Tile-Cache=%q)", got)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("upstream hits = %d, want 1", n)
	}
}

// One unreachable or refusing tile host must not mean no map: the next one is tried.
func TestTileProxyFallsBackToSecondUpstream(t *testing.T) {
	bad := upstream(t, http.StatusForbidden, "no", nil)
	defer bad.Close()
	var hits int32
	good := upstream(t, http.StatusOK, "GOODTILE", &hits)
	defer good.Close()
	_, h := newTileServer(t,
		TileUpstream{Name: "first", URL: staticURL(bad.URL)},
		TileUpstream{Name: "second", URL: staticURL(good.URL)},
	)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tiles/10/512/340.png", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "GOODTILE" {
		t.Fatalf("status = %d body = %q", rec.Code, rec.Body.String())
	}
	if src := rec.Header().Get("X-Tile-Source"); src != "second" {
		t.Fatalf("source = %q, want the fallback", src)
	}
}

// When nothing can be fetched the answer is a plain 404, not a 5xx the map would retry in a
// loop, and not a blank tile pretending to be a map.
func TestTileProxySaysUnavailableWhenAllUpstreamsFail(t *testing.T) {
	bad := upstream(t, http.StatusInternalServerError, "boom", nil)
	defer bad.Close()
	_, h := newTileServer(t, TileUpstream{Name: "only", URL: staticURL(bad.URL)})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tiles/10/512/340.png", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// Out-of-range coordinates are refused before any fetch: an unchecked proxy is a way to make
// the service request arbitrary upstream paths.
func TestTileProxyRejectsOutOfRangeTiles(t *testing.T) {
	var hits int32
	up := upstream(t, http.StatusOK, "PNGDATA", &hits)
	defer up.Close()
	_, h := newTileServer(t, TileUpstream{Name: "test", URL: staticURL(up.URL)})

	for _, path := range []string{
		"/tiles/25/1/1.png",  // zoom beyond the limit
		"/tiles/1/5/0.png",   // x outside 2^1
		"/tiles/1/0/5.png",   // y outside 2^1
		"/tiles/abc/1/1.png", // not a number
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want a refusal", path, rec.Code)
		}
	}
	if n := atomic.LoadInt32(&hits); n != 0 {
		t.Fatalf("upstream was called %d times for rejected tiles", n)
	}
}

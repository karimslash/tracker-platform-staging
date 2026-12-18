package ingest

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TileUpstream is one basemap tile source the service fetches on the browser's behalf.
// Tiles are fetched server-side on purpose: on some networks the public tile hosts are
// unreachable while our own origin is not, and no client-side fallback can fix that. The
// browser then talks to exactly one host, ours.
type TileUpstream struct {
	Name string
	URL  func(z, x, y int) string
}

// DefaultTileUpstreams are tried in order: OpenStreetMap first, then Esri World Imagery.
// Both require attribution, which the map page displays next to the map.
var DefaultTileUpstreams = []TileUpstream{
	{Name: "openstreetmap", URL: func(z, x, y int) string {
		return fmt.Sprintf("https://tile.openstreetmap.org/%d/%d/%d.png", z, x, y)
	}},
	{Name: "esri", URL: func(z, x, y int) string {
		return fmt.Sprintf("https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/%d/%d/%d", z, y, x)
	}},
}

// tileUserAgent identifies this service to the tile hosts, as their usage policies require.
// A proxy without one looks like a scraper and gets refused.
const tileUserAgent = "tracker-platform/1.0 (+https://github.com/karimslash/tracker-platform)"

type tileEntry struct {
	body   []byte
	ctype  string
	source string
}

// tileCache keeps recently used tiles in memory. A screen of tiles is requested again every
// time someone pans back over the same street, so a modest cache removes most upstream
// traffic without holding much memory.
type tileCache struct {
	mu    sync.Mutex
	items map[string]tileEntry
	order []string
	max   int
}

func newTileCache(max int) *tileCache {
	return &tileCache{items: map[string]tileEntry{}, max: max}
}

func (c *tileCache) get(key string) (tileEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	return e, ok
}

func (c *tileCache) put(key string, e tileEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.items[key]; !exists {
		c.order = append(c.order, key)
	}
	c.items[key] = e
	for len(c.order) > c.max {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.items, oldest)
	}
}

func (s *Server) tileClient() *http.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Tiles == nil {
		s.Tiles = &http.Client{Timeout: 8 * time.Second}
	}
	return s.Tiles
}

// tile serves /tiles/{z}/{x}/{y}.png from our own origin, caching what it fetches.
func (s *Server) tile(w http.ResponseWriter, r *http.Request) {
	z, err1 := strconv.Atoi(r.PathValue("z"))
	x, err2 := strconv.Atoi(r.PathValue("x"))
	// The path ends in .png for the browser's benefit; a wildcard segment cannot carry a
	// suffix in Go's routing, so the extension is stripped here instead.
	y, err3 := strconv.Atoi(strings.TrimSuffix(r.PathValue("y"), ".png"))
	if err1 != nil || err2 != nil || err3 != nil {
		http.Error(w, "bad tile coordinates", http.StatusBadRequest)
		return
	}
	// The bounds are checked rather than trusted: an out-of-range tile is either a request
	// for something that cannot exist or an attempt to make us fetch an arbitrary path.
	if z < 0 || z > 19 {
		http.Error(w, "zoom out of range", http.StatusBadRequest)
		return
	}
	limit := 1 << z
	if x < 0 || y < 0 || x >= limit || y >= limit {
		http.Error(w, "tile out of range", http.StatusBadRequest)
		return
	}
	if !s.allow("tiles:"+clientIP(r), 600, s.Now()) {
		http.Error(w, "too many tiles", http.StatusTooManyRequests)
		return
	}

	key := fmt.Sprintf("%d/%d/%d", z, x, y)
	if e, ok := s.tileCache.get(key); ok {
		serveTile(w, e, true)
		return
	}
	var lastErr error
	for _, up := range s.TileUpstreams {
		e, err := s.fetchTile(r, up, z, x, y)
		if err != nil {
			lastErr = err
			continue
		}
		s.tileCache.put(key, e)
		serveTile(w, e, false)
		return
	}
	s.Log.Warn("tile fetch failed", "tile", key, "err", lastErr)
	// Not a 5xx: the map must not sit in a retry loop over one missing tile. A 404 tells the
	// browser there is nothing here, and the page's own banner explains what that means.
	http.Error(w, "tile unavailable", http.StatusNotFound)
}

func (s *Server) fetchTile(r *http.Request, up TileUpstream, z, x, y int) (tileEntry, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, up.URL(z, x, y), nil)
	if err != nil {
		return tileEntry{}, err
	}
	req.Header.Set("User-Agent", tileUserAgent)
	req.Header.Set("Accept", "image/png,image/jpeg,image/*;q=0.8")
	resp, err := s.tileClient().Do(req)
	if err != nil {
		return tileEntry{}, fmt.Errorf("%s: %w", up.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return tileEntry{}, fmt.Errorf("%s: status %d", up.Name, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return tileEntry{}, fmt.Errorf("%s: %w", up.Name, err)
	}
	if len(body) == 0 {
		return tileEntry{}, fmt.Errorf("%s: empty body", up.Name)
	}
	ctype := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ctype, "image/") {
		ctype = "image/png"
	}
	return tileEntry{body: body, ctype: ctype, source: up.Name}, nil
}

func serveTile(w http.ResponseWriter, e tileEntry, cached bool) {
	w.Header().Set("Content-Type", e.ctype)
	// A tile is immutable for its coordinate, so the browser and any edge cache may keep it
	// for a week; that is also what keeps the upstream hosts happy.
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	w.Header().Set("X-Tile-Source", e.source)
	if cached {
		w.Header().Set("X-Tile-Cache", "hit")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(e.body)
}

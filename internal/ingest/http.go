package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/karim/tracker/internal/alert"
	"github.com/karim/tracker/internal/auth"
	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
	"github.com/karim/tracker/internal/trip"
)

// Server is the HTTP face of the platform: the device ingestion endpoint, a health
// check, and a small read endpoint used to prove that a report was stored.
type Server struct {
	Reg   *protocol.Registry
	Store store.Store
	Log   *slog.Logger
	Token string // bearer token for read endpoints; empty means reads are closed
	Now   func() time.Time
	// MaxAge is how old a report may be and still be accepted. Zero means the default from
	// DefaultLimits. It exists because a desert route can go days offline and deliver its
	// backlog afterwards.
	MaxAge time.Duration
	// Ready reports whether storage is available. Nil means always ready. When it returns
	// false the data endpoints answer 503, because the process is up and its database is
	// not, and that must not look like a client error.
	Ready func() bool
	// GapAfter is how long a silence must last to be drawn as a gap instead of a segment.
	// Zero means trip.DefaultGapAfter.
	GapAfter time.Duration
	// OfflineAfter is how long a device may stay silent before it is called offline.
	// Zero means the default: five minutes, which is several missed reports for a phone.
	OfflineAfter time.Duration
	// TileUpstreams are the basemap tile sources this service fetches for the browser, in
	// order. Empty means DefaultTileUpstreams. They are fetched here, not by the browser,
	// because a network that cannot reach the tile hosts can still reach us.
	TileUpstreams []TileUpstream
	// Tiles is the client used for those fetches. Nil means a client with a timeout.
	Tiles *http.Client
	// Loc is the fleet's calendar, for reports that cut days at local midnight. Nil means UTC.
	Loc *time.Location
	// Auth holds people and sessions. Nil means the embedded staging accounts.
	Auth auth.Store
	// Devices is the writable device registry, for the administration screen. Nil means this
	// process has no database and the screen says so instead of pretending to save.
	Devices DeviceAdmin
	// Zones holds the geofences and the alerts they produced. Nil means this process has no
	// database and the alerts screens say so instead of pretending to save.
	Zones alert.Store
	// Engine remembers where each vehicle was relative to each zone, so an alert is written
	// when the state changes and not once per position. Nil disables evaluation.
	Engine *alert.Engine

	zoneMu    sync.Mutex
	zoneCache map[string]cachedZones

	// CORSOrigins are the browser origins allowed to read this API. The map page is
	// published as a static site on another host, so it has to be named here; the token is
	// still required for every read, so an origin alone is not a way in.
	CORSOrigins []string

	tileCache *tileCache

	mu      sync.Mutex
	windows map[string]*window
}

type window struct {
	start time.Time
	count int
}

// allow is a fixed-window limiter: cheap, predictable, and enough to stop one client
// from filling the database or a script from guessing device ids.
func (s *Server) allow(ip string, limit int, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.windows == nil {
		s.windows = map[string]*window{}
	}
	w := s.windows[ip]
	if w == nil || now.Sub(w.start) >= time.Minute {
		s.windows[ip] = &window{start: now, count: 1}
		return true
	}
	w.count++
	return w.count <= limit
}

func clientIP(r *http.Request) string {
	// Render and every other proxy put the caller in X-Forwarded-For; the left-most
	// entry is the client. Fall back to the socket address when there is no proxy.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) authorized(r *http.Request) bool {
	if s.Token == "" {
		return false
	}
	got := r.URL.Query().Get("token")
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		got = strings.TrimPrefix(h, "Bearer ")
	}
	return subtleEqual(got, s.Token)
}

// subtleEqual compares without an early exit, so the token cannot be guessed by timing.
func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// Handler wires the routes. Kept explicit: one place to see every way in.
func (s *Server) Handler() http.Handler {
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.OfflineAfter == 0 {
		s.OfflineAfter = 5 * time.Minute
	}
	if s.Auth == nil {
		if users, err := auth.SeedUsers(); err == nil {
			s.Auth = auth.NewMemory(users)
		} else {
			s.Log.Error("seed users", "err", err)
		}
	}
	if len(s.TileUpstreams) == 0 {
		s.TileUpstreams = DefaultTileUpstreams
	}
	if s.tileCache == nil {
		s.tileCache = newTileCache(2048)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.health)
	mux.HandleFunc("GET /tiles/{z}/{x}/{y}", s.tile)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /api/me", s.me)
	mux.HandleFunc("GET /api/admin/data", s.adminData)
	mux.HandleFunc("POST /api/admin/companies", s.adminCreateCompany)
	mux.HandleFunc("POST /api/admin/users", s.adminCreateUser)
	mux.HandleFunc("POST /api/admin/users/{id}", s.adminUpdateUser)
	mux.HandleFunc("POST /api/admin/users/{id}/password", s.adminResetPassword)
	mux.HandleFunc("POST /api/admin/users/{id}/disabled", s.adminSetDisabled)
	mux.HandleFunc("DELETE /api/admin/users/{id}", s.adminDeleteUser)
	mux.HandleFunc("GET /api/admin/billing", s.billingData)
	mux.HandleFunc("POST /api/admin/subscriptions", s.adminSetSubscription)
	mux.HandleFunc("POST /api/admin/invoices", s.adminCreateInvoice)
	mux.HandleFunc("POST /api/admin/invoices/{id}/paid", s.adminMarkInvoicePaid)
	mux.HandleFunc("DELETE /api/admin/invoices/{id}", s.adminDeleteInvoice)
	mux.HandleFunc("POST /api/admin/devices/{imei}", s.adminUpdateDevice)
	mux.HandleFunc("GET /api/my/devices", s.myDevices)
	// One app, one entry: /app is the address the person is given, and /panel keeps working
	// because links already sent must not die.
	mux.HandleFunc("GET /app", s.panelPage)
	mux.HandleFunc("GET /panel", s.panelPage)
	mux.HandleFunc("/api/ingest/osmand", s.osmand)
	mux.HandleFunc("/api/positions/latest", s.latest)
	mux.HandleFunc("/api/devices/status", s.deviceStatus)
	mux.HandleFunc("GET /api/reports/daily", s.dailyReport)
	mux.HandleFunc("GET /api/zones", s.listZones)
	mux.HandleFunc("POST /api/zones", s.createZone)
	mux.HandleFunc("DELETE /api/zones/{id}", s.deleteZone)
	mux.HandleFunc("GET /api/alerts", s.listAlerts)
	mux.HandleFunc("POST /api/alerts/seen", s.markAllAlertsSeen)
	mux.HandleFunc("POST /api/alerts/{id}/seen", s.markAlertSeen)
	mux.HandleFunc("/api/trips", s.trips)
	mux.HandleFunc("/map", s.mapPage)
	mux.HandleFunc("/", s.page)
	return s.withCORS(mux)
}

// DefaultCORSOrigins is where the static map page is published.
var DefaultCORSOrigins = []string{"https://karimslash.github.io"}

func (s *Server) originAllowed(origin string) bool {
	allowed := s.CORSOrigins
	if len(allowed) == 0 {
		allowed = DefaultCORSOrigins
	}
	for _, a := range allowed {
		if a == "*" || a == origin {
			return true
		}
	}
	return false
}

// withCORS lets the published page read the API from another origin. It answers the
// preflight too, so a browser that asks first is not left guessing.
func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			if origin != "" && s.originAllowed(origin) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) storageReady() bool {
	if s.Ready == nil {
		return true
	}
	return s.Ready()
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	pos, ev := s.Store.Counts()
	state := "ready"
	if !s.storageReady() {
		state = "connecting"
	}
	// The health check answers 200 while the database is still being reached: the process
	// is alive and the port is open, which is what the host needs to know. The storage
	// state is reported beside it, not folded into the status code.
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "db": state, "positions": pos, "events": ev})
}

// notReady writes the one refusal the data endpoints share.
func (s *Server) notReady(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "10")
	http.Error(w, "storage is not ready yet, retry shortly", http.StatusServiceUnavailable)
}

func (s *Server) osmand(w http.ResponseWriter, r *http.Request) {
	now := s.Now().UTC()
	if !s.allow(clientIP(r), 120, now) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, "malformed form", http.StatusBadRequest)
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	vals := r.URL.Query()
	if r.Method == http.MethodPost {
		for k, v := range r.PostForm {
			vals[k] = v
		}
	}

	lim := DefaultLimits()
	if s.MaxAge > 0 {
		lim.MaxAge = s.MaxAge
	}
	reading, err := ParseOsmAndLimits(vals, now, lim)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrNoDevice) {
			status = http.StatusUnauthorized
		}
		s.Log.Warn("osmand rejected", "err", err, "ip", clientIP(r))
		http.Error(w, err.Error(), status)
		return
	}

	if !s.storageReady() {
		s.notReady(w)
		return
	}

	device, ok := s.Reg.Get(reading.DeviceID)
	if !ok {
		// An unregistered device learns only that it is refused, never which ids exist.
		s.Log.Warn("osmand unknown device", "device", reading.DeviceID, "ip", clientIP(r))
		http.Error(w, "unknown device", http.StatusUnauthorized)
		return
	}

	p := protocol.Position{
		Protocol:  "osmand",
		DeviceID:  reading.DeviceID,
		Lat:       reading.Lat,
		Lon:       reading.Lon,
		SpeedKmh:  reading.SpeedKmh,
		Course:    reading.Course,
		AccuracyM: reading.Accuracy,
		Battery:   reading.Battery,
		Valid:     true,
		Timestamp: reading.Timestamp,
		Raw:       []byte(r.URL.RawQuery),
	}
	if err := s.Store.SavePosition(r.Context(), p, device); err != nil {
		s.Log.Error("osmand store failed", "err", err, "device", device.Plate)
		http.Error(w, "store failed", http.StatusInternalServerError)
		return
	}
	s.Log.Info("osmand stored", "device", device.Plate, "lat", p.Lat, "lon", p.Lon, "speed", p.SpeedKmh)
	// The zone check runs on the stored position, so an alert cannot exist for a point the
	// database does not have.
	s.observeDevice(r.Context(), device, p)
	// Traccar answers with the number of records it accepted; clients log this value.
	fmt.Fprint(w, "1")
}

func (s *Server) latest(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !u.Can(auth.CapPositions) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !s.storageReady() {
		s.notReady(w)
		return
	}
	if !s.allow(clientIP(r), 60, s.Now()) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	// Asking for a device you may not see is answered as if it did not exist: a 403 would
	// confirm the id belongs to someone else.
	if want := r.URL.Query().Get("device"); want != "" {
		d, ok := s.Reg.Get(want)
		if !ok || !visibleDevice(u, d) {
			http.Error(w, "device not found", http.StatusNotFound)
			return
		}
	}
	// Recent returns the newest positions across the fleet, so a device filter applied after a
	// small limit finds nothing whenever the newest row belongs to another vehicle - "this
	// device has not sent a position yet" about a device that reported five seconds ago. Ask
	// for a window wide enough to hold the device, then cut back to the limit asked for.
	window := limit
	if r.URL.Query().Get("device") != "" {
		window = limit * 50
		if window < 500 {
			window = 500
		}
		if window > 2000 {
			window = 2000
		}
	}
	positions := s.Store.Recent(window)
	kept := positions[:0]
	for _, p := range positions {
		d, ok := s.Reg.Get(p.DeviceID)
		if !ok || !visibleDevice(u, d) {
			continue
		}
		if want := r.URL.Query().Get("device"); want != "" && p.DeviceID != want {
			continue
		}
		kept = append(kept, p)
	}
	positions = kept
	if len(positions) > limit {
		positions = positions[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"positions": positions})
}

// trips answers the question the map actually needs: which parts of this trip were
// measured, and where the vehicle disappeared. Distance and average speed come back
// computed over measured segments only.
func (s *Server) trips(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !u.Can(auth.CapTrips) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !s.allow(clientIP(r), 60, s.Now()) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	limit := 500
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 2000 {
			limit = n
		}
	}
	if !s.storageReady() {
		s.notReady(w)
		return
	}
	want := r.URL.Query().Get("device")
	if want != "" {
		d, ok := s.Reg.Get(want)
		if !ok || !visibleDevice(u, d) {
			http.Error(w, "device not found", http.StatusNotFound)
			return
		}
	}
	positions := s.Store.Recent(limit)
	points := make([]trip.Point, 0, len(positions))
	// Recent is newest first; the builder needs oldest first.
	for i := len(positions) - 1; i >= 0; i-- {
		p := positions[i]
		if want != "" && p.DeviceID != want {
			continue
		}
		if d, ok := s.Reg.Get(p.DeviceID); !ok || !visibleDevice(u, d) {
			continue
		}
		points = append(points, trip.Point{Lat: p.Lat, Lon: p.Lon,
			At: time.Unix(p.Timestamp, 0).UTC(), SpeedKmh: p.SpeedKmh})
	}
	writeJSON(w, http.StatusOK, trip.Build(points, s.GapAfter))
}

// deviceStatus answers the offline question directly: for each registered device, when
// it last reported, how long ago that was, and whether that counts as online.
func (s *Server) deviceStatus(w http.ResponseWriter, r *http.Request) {
	// The token is the owner's view of the whole fleet; a signed-in person gets the same answer
	// narrowed to the devices their role covers. The map view inside the app uses the session,
	// so this endpoint must take it, and must not become a way around the scope rule.
	u, _ := s.caller(r)
	if u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !s.allow(clientIP(r), 60, s.Now()) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	if !s.storageReady() {
		s.notReady(w)
		return
	}
	seen := s.Store.LastSeen()
	now := s.Now().UTC()
	type row struct {
		Device     string `json:"device"`
		Plate      string `json:"plate"`
		LastSeen   string `json:"last_seen,omitempty"`
		AgeSeconds int64  `json:"age_seconds"`
		Online     bool   `json:"online"`
		Demo       bool   `json:"demo"`
	}
	out := make([]row, 0, 8)
	for _, d := range s.Reg.All() {
		ref := d.Key()
		if ref == "" || !u.Allows(scopeOf(d), ref) {
			continue
		}
		e := row{Device: ref, Plate: d.Plate, Demo: d.Demo}
		if at, ok := seen[ref]; ok {
			e.LastSeen = at.UTC().Format(time.RFC3339)
			e.AgeSeconds = int64(now.Sub(at).Seconds())
			e.Online = now.Sub(at) <= s.OfflineAfter
		} else {
			e.AgeSeconds = -1 // never reported
		}
		out = append(out, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"offline_after_seconds": int64(s.OfflineAfter.Seconds()),
		"devices":               out,
	})
}

var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="ar" dir="rtl"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>منصة التتبّع — حالة الخدمة</title>
<style>
body{font-family:system-ui,"Segoe UI",Tahoma,sans-serif;background:#0f172a;color:#e2e8f0;margin:0;padding:24px}
h1{font-size:20px;margin:0 0 4px}p.sub{color:#94a3b8;margin:0 0 20px;font-size:14px}
.grid{display:flex;gap:12px;flex-wrap:wrap;margin-bottom:20px}
.card{background:#1e293b;border:1px solid #334155;border-radius:10px;padding:12px 16px;min-width:120px}
.card b{display:block;font-size:22px;color:#38bdf8}
.card span{font-size:12px;color:#94a3b8}
table{width:100%;border-collapse:collapse;font-size:13px}
th,td{padding:6px 8px;border-bottom:1px solid #334155;text-align:right}
th{color:#94a3b8;font-weight:500}
code{background:#0b1220;padding:1px 5px;border-radius:4px;font-size:12px}
.note{color:#94a3b8;font-size:13px;margin-top:16px}
</style></head><body>
<h1>منصة التتبّع — الخدمة تعمل</h1>
<p class="sub">هذه صفحة التشخيص: تستقبل تقارير الأجهزة على <code>/api/ingest/osmand</code>.</p>
<div class="grid">
<div class="card"><b>{{.Positions}}</b><span>موقع مخزَّن</span></div>
<div class="card"><b>{{.Events}}</b><span>حدث</span></div>
<div class="card"><b>{{.Devices}}</b><span>جهاز مسجَّل</span></div>
</div>
{{if .Rows}}
<table><tr><th>الجهاز</th><th>خط العرض</th><th>خط الطول</th><th>السرعة كم/س</th><th>وقت الجهاز</th></tr>
{{range .Rows}}<tr><td>{{.Device}}</td><td>{{printf "%.5f" .Lat}}</td><td>{{printf "%.5f" .Lon}}</td><td>{{printf "%.1f" .Speed}}</td><td>{{.At}}</td></tr>{{end}}
</table>
{{else}}
<p class="note">لا مواقع معروضة. افتح الصفحة بصلاحية القراءة <code>/ ?token=…</code> لترى آخر المواقع.</p>
{{end}}
<p class="note">آخر تحديث: {{.Now}}</p>
</body></html>`))

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	pos, ev := s.Store.Counts()
	data := struct {
		Positions, Events int64
		Devices           int
		Rows              []map[string]any
		Now               string
	}{Positions: pos, Events: ev, Devices: s.Reg.Len(), Now: s.Now().UTC().Format("2006-01-02 15:04:05 UTC")}
	if s.authorized(r) {
		for _, p := range s.Store.Recent(20) {
			data.Rows = append(data.Rows, map[string]any{
				"Device": p.DeviceID, "Lat": p.Lat, "Lon": p.Lon, "Speed": p.SpeedKmh,
				"At": time.Unix(p.Timestamp, 0).UTC().Format("2006-01-02 15:04:05"),
			})
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTmpl.Execute(w, data); err != nil {
		s.Log.Error("page render", "err", err)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	// Live positions and device state are only true for a moment: a cached copy would tell
	// the operator a truck is moving when it stopped, or that a device is online when it is
	// long silent. A stale status response is worse than a slow one.
	w.Header().Set("Cache-Control", "no-store, max-age=0")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

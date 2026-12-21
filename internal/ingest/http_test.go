package ingest

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
)

func newTestServer(t *testing.T) (*Server, *store.Memory) {
	t.Helper()
	reg := protocol.NewRegistry()
	reg.Add(protocol.Device{IMEI: "201032188309001", ID: "karim-phone", Plate: "PHONE-1"})
	mem := &store.Memory{}
	return &Server{
		Reg:   reg,
		Store: mem,
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Token: "secret-token",
		Now:   func() time.Time { return time.Date(2026, 12, 18, 14, 0, 0, 0, time.UTC) },
	}, mem
}

func TestOsmandStoresPosition(t *testing.T) {
	s, mem := newTestServer(t)
	rec := httptest.NewRecorder()
	form := url.Values{"id": {"karim-phone"}, "lat": {"26.42"}, "lon": {"50.08"}, "speed": {"10"}}
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/osmand", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Body.String()) != "1" {
		t.Fatalf("body = %q, want 1", rec.Body.String())
	}
	if len(mem.Positions) != 1 {
		t.Fatalf("stored = %d positions", len(mem.Positions))
	}
	if got := mem.Positions[0].SpeedKmh; got < 18.51 || got > 18.53 {
		t.Fatalf("speed = %v", got)
	}
	if mem.Positions[0].DeviceID != "karim-phone" {
		t.Fatalf("device = %q", mem.Positions[0].DeviceID)
	}
}

func TestOsmandRejectsUnknownDevice(t *testing.T) {
	s, mem := newTestServer(t)
	rec := httptest.NewRecorder()
	form := url.Values{"id": {"someone-else"}, "lat": {"26.42"}, "lon": {"50.08"}}
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/osmand", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if len(mem.Positions) != 0 {
		t.Fatalf("unknown device stored %d positions", len(mem.Positions))
	}
}

func TestOsmandRejectsBadNumbers(t *testing.T) {
	s, mem := newTestServer(t)
	for _, form := range []url.Values{
		{"id": {"karim-phone"}, "lat": {"999"}, "lon": {"50"}},
		{"id": {"karim-phone"}, "lat": {"26"}, "lon": {"abc"}},
		{"lat": {"26"}, "lon": {"50"}},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/ingest/osmand?"+form.Encode(), nil)
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d for %v", rec.Code, form)
		}
	}
	if len(mem.Positions) != 0 {
		t.Fatalf("bad input stored %d positions", len(mem.Positions))
	}
}

func TestOsmandAcceptsGet(t *testing.T) {
	s, mem := newTestServer(t)
	rec := httptest.NewRecorder()
	q := url.Values{"id": {"karim-phone"}, "lat": {"26.42"}, "lon": {"50.08"}}
	req := httptest.NewRequest(http.MethodGet, "/api/ingest/osmand?"+q.Encode(), nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(mem.Positions) != 1 {
		t.Fatalf("stored = %d", len(mem.Positions))
	}
}

func TestOsmandRateLimit(t *testing.T) {
	s, mem := newTestServer(t)
	body := url.Values{"id": {"karim-phone"}, "lat": {"26.42"}, "lon": {"50.08"}}.Encode()
	var last int
	for i := 0; i < 125; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/ingest/osmand", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "203.0.113.9:5555"
		s.Handler().ServeHTTP(rec, req)
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("last status = %d, want 429", last)
	}
	if len(mem.Positions) > 121 {
		t.Fatalf("rate limit let %d positions through", len(mem.Positions))
	}
}

func TestLatestRequiresToken(t *testing.T) {
	s, mem := newTestServer(t)
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 26.4, Lon: 50.0}, protocol.Device{})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/positions/latest", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/positions/latest", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("with token status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "karim-phone") {
		t.Fatalf("body missing the device: %s", rec.Body.String())
	}
}

func TestPageHidesPositionsWithoutToken(t *testing.T) {
	s, mem := newTestServer(t)
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 26.4, Lon: 50.0}, protocol.Device{})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "26.4") {
		t.Fatal("page leaked a position without a token")
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?token=secret-token", nil))
	if !strings.Contains(rec.Body.String(), "26.4") {
		t.Fatal("page did not show the position with a token")
	}
}

func TestOsmandStoresAccuracyAndBattery(t *testing.T) {
	s, mem := newTestServer(t)
	rec := httptest.NewRecorder()
	form := url.Values{"id": {"karim-phone"}, "lat": {"26.42"}, "lon": {"50.08"},
		"accuracy": {"7.5"}, "batt": {"64"}}
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/osmand", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(mem.Positions) != 1 {
		t.Fatalf("stored = %d", len(mem.Positions))
	}
	if mem.Positions[0].AccuracyM != 7.5 || mem.Positions[0].Battery != 64 {
		t.Fatalf("accuracy/battery = %v/%v, want 7.5/64", mem.Positions[0].AccuracyM, mem.Positions[0].Battery)
	}
}

func TestDeviceStatusOfflineRule(t *testing.T) {
	s, mem := newTestServer(t) // clock is fixed at 2026-12-18 14:00:00 UTC
	now := s.Now()
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 26.4, Lon: 50.0,
		Timestamp: now.Add(-1 * time.Minute).Unix()}, protocol.Device{})
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "other", Lat: 26.4, Lon: 50.0,
		Timestamp: now.Add(-30 * time.Minute).Unix()}, protocol.Device{})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/devices/status?token=secret-token", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		OfflineAfter int64 `json:"offline_after_seconds"`
		Devices      []struct {
			Device   string `json:"device"`
			AgeSecs  int64  `json:"age_seconds"`
			Online   bool   `json:"online"`
			LastSeen string `json:"last_seen"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json: %v", err)
	}
	if body.OfflineAfter != 300 {
		t.Fatalf("offline_after_seconds = %d, want 300", body.OfflineAfter)
	}
	got := map[string]bool{}
	for _, d := range body.Devices {
		got[d.Device] = d.Online
	}
	if !got["karim-phone"] {
		t.Fatal("a device that reported a minute ago is not online")
	}
	if online, ok := got["other"]; ok && online {
		t.Fatal("a device silent for thirty minutes is reported online")
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/devices/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", rec.Code)
	}
}

// A desert gap: the device was offline for a week and delivers its backlog in one burst,
// out of order. Every point must be accepted, and the trail must read in driving order.
func TestWeekOldBacklogAcceptedAndOrdered(t *testing.T) {
	s, mem := newTestServer(t)
	now := s.Now()
	type pt struct {
		off time.Duration
		lat float64
		lon float64
	}
	// Deliberately posted in the wrong order: newest first, then the oldest.
	batch := []pt{
		{off: -24 * time.Hour, lat: 26.50, lon: 50.20},
		{off: -7 * 24 * time.Hour, lat: 26.40, lon: 50.10},
		{off: -4 * 24 * time.Hour, lat: 26.45, lon: 50.15},
	}
	for _, b := range batch {
		form := url.Values{
			"id": {"karim-phone"}, "lat": {strconv.FormatFloat(b.lat, 'f', 5, 64)},
			"lon":       {strconv.FormatFloat(b.lon, 'f', 5, 64)},
			"timestamp": {itoa(now.Add(b.off).Unix())},
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/ingest/osmand", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("backlog point %v rejected: %d %s", b.off, rec.Code, rec.Body.String())
		}
	}
	if len(mem.Positions) != 3 {
		t.Fatalf("stored %d of 3 backlog points", len(mem.Positions))
	}
	recent := mem.Recent(3)
	if len(recent) != 3 {
		t.Fatalf("recent returned %d", len(recent))
	}
	want := []float64{26.50, 26.45, 26.40}
	for i, w := range want {
		if recent[i].Lat != w {
			t.Fatalf("position %d is lat %v, want %v (order: %v)", i, recent[i].Lat, w,
				[]float64{recent[0].Lat, recent[1].Lat, recent[2].Lat})
		}
	}
}

func TestTripsEndpointSplitsAtGap(t *testing.T) {
	s, mem := newTestServer(t)
	now := s.Now()
	// Two points a minute apart, then a point three days later: two legs, one gap.
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 26.40, Lon: 50.10,
		Timestamp: now.Add(-72*time.Hour - time.Minute).Unix()}, protocol.Device{})
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 26.41, Lon: 50.10,
		Timestamp: now.Add(-72 * time.Hour).Unix()}, protocol.Device{})
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 27.50, Lon: 50.10,
		Timestamp: now.Add(-1 * time.Minute).Unix()}, protocol.Device{})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/trips?device=karim-phone&token=secret-token", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Legs []struct {
			DistanceM float64     `json:"distance_m"`
			Coords    [][]float64 `json:"coords"`
		} `json:"legs"`
		Gaps []struct {
			DurationS int64   `json:"duration_s"`
			HiddenM   float64 `json:"hidden_m"`
			Label     string  `json:"label"`
		} `json:"gaps"`
		MeasuredM float64 `json:"measured_m"`
		HiddenM   float64 `json:"hidden_m"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json: %v", err)
	}
	if len(body.Legs) != 2 || len(body.Gaps) != 1 {
		t.Fatalf("legs=%d gaps=%d, want 2 and 1", len(body.Legs), len(body.Gaps))
	}
	if body.Gaps[0].Label == "" {
		t.Fatal("gap has no label for the page")
	}
	if body.HiddenM < 100000 {
		t.Fatalf("hidden distance = %.0f m, the 120 km jump across the gap is missing", body.HiddenM)
	}
	if body.MeasuredM > 3000 {
		t.Fatalf("measured = %.0f m, the gap leaked into the measured distance", body.MeasuredM)
	}
	if len(body.Legs[0].Coords) != 2 {
		t.Fatalf("first leg has %d coordinates, want 2", len(body.Legs[0].Coords))
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/trips?device=karim-phone", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", rec.Code)
	}
}

func TestEndpointsAnswer503WhileStorageConnects(t *testing.T) {
	s, mem := newTestServer(t)
	ready := false
	s.Ready = func() bool { return ready }

	// health stays 200: the process is alive, which is what the host checks.
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200 while storage connects", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"db":"connecting"`) {
		t.Fatalf("healthz does not report the storage state: %s", rec.Body.String())
	}

	// data endpoints refuse with 503 and a retry hint, not with a client error.
	form := url.Values{"id": {"karim-phone"}, "lat": {"26.42"}, "lon": {"50.08"}}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/osmand", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ingest = %d, want 503", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("503 without Retry-After")
	}
	if len(mem.Positions) != 0 {
		t.Fatal("a write reached the store while it was not ready")
	}

	ready = true
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if !strings.Contains(rec.Body.String(), `"db":"ready"`) {
		t.Fatalf("healthz does not report ready: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/ingest/osmand", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest after ready = %d", rec.Code)
	}
}

// The map page is published on another host, so the API has to allow that origin explicitly
// and refuse everyone else. The token still guards every read.
func TestCORSAllowsThePublishedPageOnly(t *testing.T) {
	s, mem := newTestServer(t)
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 30.76, Lon: 31.34}, protocol.Device{})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/positions/latest?token=secret-token", nil)
	req.Header.Set("Origin", "https://karimslash.github.io")
	s.Handler().ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://karimslash.github.io" {
		t.Fatalf("allow-origin = %q, want the published page's origin", got)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/positions/latest?token=secret-token", nil)
	req.Header.Set("Origin", "https://evil.example")
	s.Handler().ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("allow-origin = %q for a foreign origin, want none", got)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodOptions, "/api/positions/latest", nil)
	req.Header.Set("Origin", "https://karimslash.github.io")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rec.Code)
	}
}

// The page has to work when the API is asleep, so it must never assume the API is up.
func TestMapPageCarriesRetryAndAbsoluteAPIFallback(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	page := rec.Body.String()
	for _, want := range []string{
		"https://tracker-api-2dee.onrender.com", // absolute API, the page is static now
		"RETRY_MIN",                             // retries with backoff
		"RETRY_MAX",
		"سأعيد المحاولة تلقائيًا", // and says so
		"جارٍ الاتصال بالخدمة",    // a real connecting state
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("page is missing %q", want)
		}
	}
}

// The newest rows in the fleet usually belong to some other vehicle, so a device filter applied
// after a small limit found nothing - "this device has not sent a position yet" about a vehicle
// that had reported seconds before. The zone form asks for exactly one row.
func TestLatestForOneDeviceSurvivesOtherVehiclesReporting(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	manager := login(t, h, "manager")
	now := time.Now()
	for i := 0; i < 8; i++ {
		_ = s.Store.SavePosition(t.Context(), protocol.Position{
			DeviceID: "karim-van", Lat: 30.2, Lon: 31.2, Timestamp: now.Unix() + int64(i),
		}, protocol.Device{})
	}
	rec := get(t, h, "/api/positions/latest?device=karim-phone&limit=1", manager)
	if rec.Code != http.StatusOK {
		t.Fatalf("latest = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Positions []protocol.Position `json:"positions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Positions) != 1 || out.Positions[0].DeviceID != "karim-phone" {
		t.Fatalf("positions = %+v, want the one position of karim-phone", out.Positions)
	}
}

package ingest

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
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

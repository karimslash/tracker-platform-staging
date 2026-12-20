package ingest

import (
	"encoding/csv"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/trip"
)

// reportServer builds a service with a fixed clock and one device with two days of points.
func reportServer(t *testing.T) *Server {
	t.Helper()
	s, mem := newPanelServer(t)
	loc, err := time.LoadLocation("Asia/Riyadh")
	if err != nil {
		t.Skip("no timezone database")
	}
	s.Loc = loc
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, loc)
	s.Now = func() time.Time { return now }
	// Two days of steady driving, 5 minutes apart, about 111 m per step.
	for day := 0; day < 2; day++ {
		base := time.Date(2026, 12, 19+day, 6, 0, 0, 0, loc)
		for i := 0; i < 4; i++ {
			at := base.Add(time.Duration(i) * 5 * time.Minute)
			_ = mem.SavePosition(t.Context(), protocol.Position{
				DeviceID: "karim-phone", Lat: 26.4 + float64(i)*0.001, Lon: 50.1, Timestamp: at.Unix(),
			}, protocol.Device{})
		}
	}
	return s
}

func TestDailyReportHasARowPerDay(t *testing.T) {
	s := reportServer(t)
	h := s.Handler()
	session := login(t, h, "manager")
	rec := get(t, h, "/api/reports/daily?device=karim-phone&from=2026-12-19&to=2026-12-20", session)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "2026-12-19") || !strings.Contains(body, "2026-12-20") {
		t.Fatalf("missing a day: %s", body)
	}
	if !strings.Contains(body, `"points":4`) {
		t.Fatalf("points per day are wrong: %s", body)
	}
}

// A CSV is what a fleet manager forwards to an accountant, so the Arabic has to survive it.
func TestDailyReportCSVCarriesArabicAndABOM(t *testing.T) {
	s := reportServer(t)
	h := s.Handler()
	session := login(t, h, "manager")
	rec := get(t, h, "/api/reports/daily?device=karim-phone&format=csv", session)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	raw := rec.Body.Bytes()
	if len(raw) < 3 || raw[0] != 0xEF || raw[1] != 0xBB || raw[2] != 0xBF {
		t.Fatal("the CSV does not start with a UTF-8 byte order mark, so Excel will mangle Arabic")
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("content type = %q", ct)
	}
	rows, err := csv.NewReader(strings.NewReader(string(raw[3:]))).ReadAll()
	if err != nil {
		t.Fatalf("the CSV does not parse: %v", err)
	}
	if len(rows) < 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	if rows[0][0] != "التاريخ" {
		t.Fatalf("the header is not Arabic: %q", rows[0][0])
	}
}

func TestDailyReportRefusesAnotherCompanysDevice(t *testing.T) {
	s := reportServer(t)
	h := s.Handler()
	session := login(t, h, "manager")
	rec := get(t, h, "/api/reports/daily?device=other-truck", session)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "other-truck") {
		t.Fatal("the refusal named the device")
	}
}

func TestDailyReportValidatesThePeriod(t *testing.T) {
	s := reportServer(t)
	h := s.Handler()
	session := login(t, h, "manager")
	cases := []string{
		"/api/reports/daily?device=karim-phone&from=20-12-2026",
		"/api/reports/daily?device=karim-phone&from=2026-12-20&to=2026-12-19",
		"/api/reports/daily?device=karim-phone&from=2020-01-01&to=2026-12-20",
		"/api/reports/daily",
	}
	for _, path := range cases {
		rec := get(t, h, path, session)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s -> %d, want 400 (%s)", path, rec.Code, rec.Body.String())
		}
	}
	// A period with no points is a report with no rows, not an error.
	rec := get(t, h, "/api/reports/daily?device=karim-phone&from=2026-01-01&to=2026-01-02", session)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty period -> %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"days":[]`) {
		t.Fatalf("an empty period should say so: %s", rec.Body.String())
	}
}

func TestDailyReportNeedsTheTripsCapability(t *testing.T) {
	s := reportServer(t)
	h := s.Handler()
	// Every role in the fixture has trips.view, so this checks the anonymous case and the
	// guard order: no session is a 401 before anything else is considered.
	rec := get(t, h, "/api/reports/daily?device=karim-phone", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous -> %d, want 401", rec.Code)
	}
	_ = trip.DefaultGapAfter
}

package ingest

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/karim/tracker/internal/auth"
	"github.com/karim/tracker/internal/trip"
)

// The daily report. One vehicle, a period, one row per day: how far it actually drove.
//
// Two rules are visible in this file. The period is read in the fleet's own timezone, because
// a day that starts at UTC midnight is the wrong day for the person reading it. And a silence
// is a gap, not distance - the same rule the trips screen uses, so the two screens cannot
// disagree about what a vehicle drove.

// reportLoc is the fleet's calendar. It is a field so a test can fix it.
func (s *Server) reportLoc() *time.Location {
	if s.Loc != nil {
		return s.Loc
	}
	return time.UTC
}

type reportDay struct {
	Date       string  `json:"date"`
	DistanceM  float64 `json:"distance_m"`
	DistanceKM float64 `json:"distance_km"`
	Points     int     `json:"points"`
	Gaps       int     `json:"gaps"`
	GapSeconds int64   `json:"gap_seconds"`
	FirstAt    string  `json:"first_at,omitempty"`
	LastAt     string  `json:"last_at,omitempty"`
	Measured   bool    `json:"measured"`
}

// parseDay reads a date in the one format the product accepts and says so when it cannot.
func parseDay(s string, loc *time.Location) (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01-02", s, loc)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// dailyReport serves the JSON, and the CSV when format=csv is asked for.
func (s *Server) dailyReport(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	if !u.Can(auth.CapTrips) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية التقارير"})
		return
	}
	if !s.allow("reports:"+clientIP(r), 60, s.Now()) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "طلبات كثيرة، انتظر دقيقة"})
		return
	}
	if !s.storageReady() {
		s.notReady(w)
		return
	}
	loc := s.reportLoc()
	deviceRef := strings.TrimSpace(r.URL.Query().Get("device"))
	if deviceRef == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "اختر جهازًا"})
		return
	}
	d, ok := s.Reg.Get(deviceRef)
	if !ok || !visibleDevice(u, d) {
		// The same answer for "no such device" and "not yours": the second is not something
		// the caller gets to learn.
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "جهاز غير موجود"})
		return
	}
	ref := d.Key()

	today := s.Now().In(loc)
	from := today.AddDate(0, 0, -6)
	to := today
	if raw := r.URL.Query().Get("from"); raw != "" {
		t, ok := parseDay(raw, loc)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "تاريخ البداية غير صالح، الصيغة سنة-شهر-يوم"})
			return
		}
		from = t
	}
	if raw := r.URL.Query().Get("to"); raw != "" {
		t, ok := parseDay(raw, loc)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "تاريخ النهاية غير صالح، الصيغة سنة-شهر-يوم"})
			return
		}
		to = t
	}
	if to.Before(from) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "تاريخ النهاية قبل البداية"})
		return
	}
	if to.Sub(from) > 366*24*time.Hour {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "أطول فترة يقبلها التقرير سنة واحدة"})
		return
	}
	// The period is inclusive of the last day, so a report for one day is from=to=that day.
	end := to.AddDate(0, 0, 1)

	points, err := s.Store.Range(r.Context(), ref, from, end, 20000)
	if err != nil {
		s.Log.Error("report range", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة المواقع"})
		return
	}
	pts := make([]trip.Point, 0, len(points))
	for _, p := range points {
		pts = append(pts, trip.Point{Lat: p.Lat, Lon: p.Lon, At: time.Unix(p.Timestamp, 0).UTC(), SpeedKmh: p.SpeedKmh})
	}
	days := trip.Daily(pts, loc, s.gapAfter())
	rows := make([]reportDay, 0, len(days))
	for _, day := range days {
		rows = append(rows, reportDay{
			Date: day.Date, DistanceM: day.DistanceM, DistanceKM: day.DistanceM / 1000,
			Points: day.Points, Gaps: day.Gaps, GapSeconds: day.GapSeconds,
			FirstAt: day.FirstAt, LastAt: day.LastAt, Measured: day.Measured,
		})
	}
	total := trip.Total(days)

	if r.URL.Query().Get("format") == "csv" {
		s.writeReportCSV(w, ref, rows, total)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device":      ref,
		"plate":       d.Plate,
		"demo":        d.Demo,
		"from":        from.Format("2006-01-02"),
		"to":          to.Format("2006-01-02"),
		"timezone":    loc.String(),
		"days":        rows,
		"total_m":     total.DistanceM,
		"points":      total.Points,
		"gaps":        total.Gaps,
		"gap_seconds": total.GapSeconds,
	})
}

// writeReportCSV writes the same numbers as a file Excel opens with Arabic intact. The byte
// order mark is what makes Excel read UTF-8 instead of mangling every Arabic letter.
func (s *Server) writeReportCSV(w http.ResponseWriter, ref string, rows []reportDay, total trip.Day) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=\"report-%s.csv\"", safeFile(ref)))
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return
	}
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"التاريخ", "المسافة (كم)", "عدد الإشارات", "الانقطاعات", "ثواني الانقطاع", "أول إشارة", "آخر إشارة"})
	for _, d := range rows {
		_ = cw.Write([]string{
			d.Date,
			strconv.FormatFloat(d.DistanceKM, 'f', 2, 64),
			strconv.Itoa(d.Points),
			strconv.Itoa(d.Gaps),
			strconv.FormatInt(d.GapSeconds, 10),
			d.FirstAt,
			d.LastAt,
		})
	}
	_ = cw.Write([]string{
		"الإجمالي",
		strconv.FormatFloat(total.DistanceM/1000, 'f', 2, 64),
		strconv.Itoa(total.Points),
		strconv.Itoa(total.Gaps),
		strconv.FormatInt(total.GapSeconds, 10),
		"", "",
	})
	cw.Flush()
}

// safeFile keeps the download name to characters a filesystem and a header both accept.
func safeFile(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	if b.Len() == 0 {
		return "device"
	}
	return b.String()
}

// gapAfter is the server's gap threshold, with the same default the trips screen uses.
func (s *Server) gapAfter() time.Duration {
	if s.GapAfter > 0 {
		return s.GapAfter
	}
	return trip.DefaultGapAfter
}

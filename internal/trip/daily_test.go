package trip

import (
	"testing"
	"time"
)

func at(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, time.UTC)
}

// A day of steady driving: every step counts.
func TestDailyCountsASteadyDay(t *testing.T) {
	pts := []Point{
		{Lat: 26.4000, Lon: 50.1000, At: at(2026, 12, 20, 6, 0)},
		{Lat: 26.4010, Lon: 50.1000, At: at(2026, 12, 20, 6, 5)},
		{Lat: 26.4020, Lon: 50.1000, At: at(2026, 12, 20, 6, 10)},
	}
	days := Daily(pts, time.UTC, DefaultGapAfter)
	if len(days) != 1 {
		t.Fatalf("days = %d, want 1", len(days))
	}
	if days[0].Gaps != 0 {
		t.Fatalf("gaps = %d, want 0", days[0].Gaps)
	}
	if days[0].DistanceM < 200 || days[0].DistanceM > 240 {
		t.Fatalf("distance = %.1f m, want about 222", days[0].DistanceM)
	}
}

// A silence is not distance: the vehicle was off, and the straight line across the gap is
// reported as a gap rather than billed as driving.
func TestDailyDoesNotCountAGapAsDistance(t *testing.T) {
	pts := []Point{
		{Lat: 26.4000, Lon: 50.1000, At: at(2026, 12, 20, 6, 0)},
		{Lat: 26.4100, Lon: 50.1000, At: at(2026, 12, 20, 6, 5)},
		// Six hours later, 40 km away: a tracker that was off, not a vehicle that flew.
		{Lat: 26.7600, Lon: 50.1000, At: at(2026, 12, 20, 12, 5)},
	}
	days := Daily(pts, time.UTC, DefaultGapAfter)
	if len(days) != 1 {
		t.Fatalf("days = %d", len(days))
	}
	if days[0].Gaps != 1 {
		t.Fatalf("gaps = %d, want 1", days[0].Gaps)
	}
	if days[0].DistanceM > 1200 {
		t.Fatalf("the gap leaked into the distance: %.0f m", days[0].DistanceM)
	}
	if days[0].GapSeconds < 6*3600 {
		t.Fatalf("gap seconds = %d, want at least six hours", days[0].GapSeconds)
	}
}

// The day is cut at local midnight: 01:00 in Riyadh is that day, not yesterday in UTC.
func TestDailyCutsAtLocalMidnight(t *testing.T) {
	riyadh, err := time.LoadLocation("Asia/Riyadh")
	if err != nil {
		t.Skip("no timezone database")
	}
	// 22:30 UTC on the 19th is 01:30 on the 20th in Riyadh.
	pts := []Point{
		{Lat: 26.4, Lon: 50.1, At: time.Date(2026, 12, 19, 22, 30, 0, 0, time.UTC)},
		{Lat: 26.401, Lon: 50.1, At: time.Date(2026, 12, 19, 22, 35, 0, 0, time.UTC)},
	}
	days := Daily(pts, riyadh, DefaultGapAfter)
	if len(days) != 1 || days[0].Date != "2026-12-20" {
		t.Fatalf("days = %+v, want one day dated 2026-12-20", days)
	}
}

// An empty period is not an error: it is a report with no rows, which the screen says out loud.
func TestDailyWithNoPoints(t *testing.T) {
	if days := Daily(nil, time.UTC, DefaultGapAfter); days != nil {
		t.Fatalf("days = %+v, want nil", days)
	}
}

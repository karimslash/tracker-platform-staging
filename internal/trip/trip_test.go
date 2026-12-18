package trip

import (
	"testing"
	"time"
)

func pt(at time.Time, lat, lon float64) Point { return Point{Lat: lat, Lon: lon, At: at} }

// A measured drive of three points: the distance is the sum of the two hops.
func TestBuildMeasuresContinuousDrive(t *testing.T) {
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	pts := []Point{
		pt(base, 26.4000, 50.1000),
		pt(base.Add(1*time.Minute), 26.4100, 50.1000),
		pt(base.Add(2*time.Minute), 26.4200, 50.1000),
	}
	s := Build(pts, DefaultGapAfter)
	if len(s.Legs) != 1 || len(s.Gaps) != 0 {
		t.Fatalf("legs=%d gaps=%d, want 1 and 0", len(s.Legs), len(s.Gaps))
	}
	if s.MeasuredM < 2150 || s.MeasuredM > 2300 {
		t.Fatalf("measured = %.0f m", s.MeasuredM)
	}
	if s.AvgKmh < 60 || s.AvgKmh > 75 {
		t.Fatalf("avg = %.1f km/h, want about 67", s.AvgKmh)
	}
	if s.HiddenM != 0 {
		t.Fatalf("hidden = %.0f, want 0", s.HiddenM)
	}
}

// The desert case: a week of silence in the middle. The straight line across the silence
// must not be counted as driven distance, the trip must split into two legs, and the gap
// must carry its own duration and hidden distance.
func TestBuildSplitsAtDesertGap(t *testing.T) {
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	pts := []Point{
		pt(base, 26.4000, 50.1000),
		pt(base.Add(1*time.Minute), 26.4100, 50.1000),
		pt(base.Add(7*24*time.Hour), 28.1000, 50.1000),
		pt(base.Add(7*24*time.Hour+time.Minute), 28.1100, 50.1000),
	}
	s := Build(pts, DefaultGapAfter)
	if len(s.Legs) != 2 {
		t.Fatalf("legs = %d, want 2", len(s.Legs))
	}
	if len(s.Gaps) != 1 {
		t.Fatalf("gaps = %d, want 1", len(s.Gaps))
	}
	g := s.Gaps[0]
	if g.DurationS != int64(7*24*3600-60) {
		t.Fatalf("gap duration = %d s", g.DurationS)
	}
	if g.HiddenM < 180000 {
		t.Fatalf("hidden distance = %.0f m, expected about 189 km", g.HiddenM)
	}
	if g.Label == "" {
		t.Fatal("gap has no label")
	}
	if s.MeasuredM > 3000 {
		t.Fatalf("measured = %.0f m, the gap leaked into the measured distance", s.MeasuredM)
	}
	if s.HiddenM < 180000 {
		t.Fatalf("hidden total = %.0f m", s.HiddenM)
	}
	// Two measured minutes covering about 2.2 km is ~67 km/h. If the week of silence
	// leaked into the average it would read well under 1 km/h, so this range is the test.
	if s.AvgKmh < 60 || s.AvgKmh > 75 {
		t.Fatalf("avg = %.1f km/h, gap time leaked into the average", s.AvgKmh)
	}
	if !s.Legs[0].Measured || s.Legs[1].Points != 2 {
		t.Fatalf("legs are not shaped as expected: %+v", s.Legs)
	}
}

func TestBuildHandlesEmptyAndSingle(t *testing.T) {
	if s := Build(nil, 0); len(s.Legs) != 0 || s.Points != 0 {
		t.Fatalf("empty: %+v", s)
	}
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	s := Build([]Point{pt(base, 26.4, 50.1)}, DefaultGapAfter)
	if len(s.Legs) != 1 || s.Legs[0].DistanceM != 0 || len(s.Gaps) != 0 {
		t.Fatalf("single: %+v", s)
	}
}

func TestDistanceIsSane(t *testing.T) {
	d := DistanceM(24.7136, 46.6753, 21.4858, 39.1925)
	if d < 800000 || d > 900000 {
		t.Fatalf("riyadh-jeddah = %.0f m", d)
	}
}

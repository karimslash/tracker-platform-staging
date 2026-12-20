package trip

import (
	"sort"
	"time"
)

// Day is one calendar day of one vehicle: how far it actually drove, over how many points,
// and how much silence interrupted it.
//
// The rule that matters is the same one the trips screen uses: a silence longer than the gap
// threshold is not distance. A tracker that was off for six hours did not travel the straight
// line between where it stopped and where it woke up, and a daily report that adds that line
// is a report a fleet manager cannot bill from.
type Day struct {
	Date       string  `json:"date"`
	DistanceM  float64 `json:"distance_m"`
	Points     int     `json:"points"`
	Gaps       int     `json:"gaps"`
	GapSeconds int64   `json:"gap_seconds"`
	FirstAt    string  `json:"first_at,omitempty"`
	LastAt     string  `json:"last_at,omitempty"`
	Measured   bool    `json:"measured"`
}

// Daily groups points into days in the given timezone and measures each day with the gap rule.
//
// Days are cut at local midnight, not UTC midnight: a delivery that ends at 01:00 in Riyadh
// belongs to that day for the person reading the report, and a report that files it under
// yesterday is one nobody trusts twice.
func Daily(points []Point, loc *time.Location, gapAfter time.Duration) []Day {
	if loc == nil {
		loc = time.UTC
	}
	if gapAfter <= 0 {
		gapAfter = DefaultGapAfter
	}
	if len(points) == 0 {
		return nil
	}
	ordered := make([]Point, len(points))
	copy(ordered, points)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].At.Before(ordered[j].At) })

	var days []Day
	var cur []Point
	curDate := ordered[0].At.In(loc).Format("2006-01-02")
	for _, p := range ordered {
		d := p.At.In(loc).Format("2006-01-02")
		if d != curDate {
			days = append(days, measure(curDate, cur, gapAfter))
			cur = nil
			curDate = d
		}
		cur = append(cur, p)
	}
	if len(cur) > 0 {
		days = append(days, measure(curDate, cur, gapAfter))
	}
	return days
}

// measure is one day: the sum of the legs, and the silences counted separately.
func measure(date string, pts []Point, gapAfter time.Duration) Day {
	d := Day{Date: date, Points: len(pts), Measured: len(pts) > 1}
	if len(pts) == 0 {
		return d
	}
	d.FirstAt = pts[0].At.UTC().Format(time.RFC3339)
	d.LastAt = pts[len(pts)-1].At.UTC().Format(time.RFC3339)
	for i := 1; i < len(pts); i++ {
		prev, p := pts[i-1], pts[i]
		silence := p.At.Sub(prev.At)
		if silence > gapAfter {
			d.Gaps++
			d.GapSeconds += int64(silence.Seconds())
			continue
		}
		d.DistanceM += DistanceM(prev.Lat, prev.Lon, p.Lat, p.Lon)
	}
	return d
}

// Total sums a set of days, for the line at the bottom of the report.
func Total(days []Day) Day {
	var t Day
	for _, d := range days {
		t.DistanceM += d.DistanceM
		t.Points += d.Points
		t.Gaps += d.Gaps
		t.GapSeconds += d.GapSeconds
	}
	return t
}

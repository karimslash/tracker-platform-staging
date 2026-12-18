// Package trip turns an ordered list of positions into measured legs and visible gaps.
//
// The rule it exists to enforce: never draw a straight line as if the vehicle drove it.
// When a device is out of coverage for days, the straight line between the last point
// before the outage and the first point after it is a fiction. It is reported as a gap,
// distance and average speed are computed over measured segments only, and the trip is
// split into legs at every gap so each leg's numbers are honest on their own.
package trip

import (
	"math"
	"strconv"
	"time"
)

// DefaultGapAfter is how long a silence has to be before it counts as a gap rather than a
// slow reporting interval. Ten minutes is several missed reports for a phone on a 10-60s
// interval and for a vehicle tracker on 30s, and short enough that a real outage is never
// smoothed over.
const DefaultGapAfter = 10 * time.Minute

const earthRadiusM = 6371000.0

// Point is one position, in the order it happened.
type Point struct {
	Lat      float64
	Lon      float64
	At       time.Time
	SpeedKmh float64
}

// Leg is a stretch of continuous reporting.
type Leg struct {
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Points    int       `json:"points"`
	DistanceM float64   `json:"distance_m"`
	DurationS int64     `json:"duration_s"`
	AvgKmh    float64   `json:"avg_kmh"`
	StartLat  float64   `json:"start_lat"`
	StartLon  float64   `json:"start_lon"`
	EndLat    float64   `json:"end_lat"`
	EndLon    float64   `json:"end_lon"`
	Measured  bool      `json:"measured"`
	// Coords is [lon, lat] per point, ready for a GeoJSON LineString.
	Coords [][]float64 `json:"coords"`
}

// Gap is a silence between two points, with the straight-line distance it hides. That
// distance is reported separately and never added to the measured total.
type Gap struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	DurationS int64     `json:"duration_s"`
	HiddenM   float64   `json:"hidden_m"`
	FromLat   float64   `json:"from_lat"`
	FromLon   float64   `json:"from_lon"`
	ToLat     float64   `json:"to_lat"`
	ToLon     float64   `json:"to_lon"`
	Label     string    `json:"label"`
}

// Summary is what the API returns and what the page draws.
type Summary struct {
	Legs       []Leg   `json:"legs"`
	Gaps       []Gap   `json:"gaps"`
	MeasuredM  float64 `json:"measured_m"`
	AvgKmh     float64 `json:"avg_kmh"`
	HiddenM    float64 `json:"hidden_m"`
	GapSeconds int64   `json:"gap_seconds"`
	FirstAt    string  `json:"first_at,omitempty"`
	LastAt     string  `json:"last_at,omitempty"`
	Points     int     `json:"points"`
}

// DistanceM is the great-circle distance between two coordinates in metres.
func DistanceM(lat1, lon1, lat2, lon2 float64) float64 {
	const rad = math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusM * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

// Build splits points into legs at gaps and totals only what was measured.
// points must be oldest first; the caller sorts.
func Build(points []Point, gapAfter time.Duration) Summary {
	if gapAfter <= 0 {
		gapAfter = DefaultGapAfter
	}
	var out Summary
	out.Points = len(points)
	if len(points) == 0 {
		return out
	}
	out.FirstAt = points[0].At.UTC().Format(time.RFC3339)
	out.LastAt = points[len(points)-1].At.UTC().Format(time.RFC3339)

	legStart := 0
	for i := 1; i < len(points); i++ {
		silence := points[i].At.Sub(points[i-1].At)
		if silence <= gapAfter {
			continue
		}
		// The leg ends at the last point before the silence. The point after it belongs to
		// the next leg, and the distance between them belongs to the gap, never to a leg:
		// including it here is exactly the straight line across the desert.
		leg := buildLeg(points[legStart:i])
		out.Legs = append(out.Legs, leg)
		out.MeasuredM += leg.DistanceM
		gap := Gap{
			From: points[i-1].At.UTC(), To: points[i].At.UTC(),
			DurationS: int64(silence.Seconds()),
			HiddenM:   DistanceM(points[i-1].Lat, points[i-1].Lon, points[i].Lat, points[i].Lon),
			FromLat:   points[i-1].Lat, FromLon: points[i-1].Lon,
			ToLat: points[i].Lat, ToLon: points[i].Lon,
		}
		out.Gaps = append(out.Gaps, gap)
		out.HiddenM += gap.HiddenM
		out.GapSeconds += gap.DurationS
		legStart = i
	}
	last := buildLeg(points[legStart:])
	out.Legs = append(out.Legs, last)
	out.MeasuredM += last.DistanceM

	var measuredSeconds int64
	for _, l := range out.Legs {
		measuredSeconds += l.DurationS
	}
	if measuredSeconds > 0 {
		out.AvgKmh = (out.MeasuredM / 1000) / (float64(measuredSeconds) / 3600)
	}
	for i := range out.Gaps {
		out.Gaps[i].Label = HumanDuration(out.Gaps[i].DurationS)
	}
	return out
}

// buildLeg measures one continuous stretch. The first point of a leg marks where the
// vehicle reappeared; the distance it travelled to get there belongs to the gap.
func buildLeg(pts []Point) Leg {
	l := Leg{
		Start: pts[0].At.UTC(), End: pts[len(pts)-1].At.UTC(), Points: len(pts),
		StartLat: pts[0].Lat, StartLon: pts[0].Lon,
		EndLat: pts[len(pts)-1].Lat, EndLon: pts[len(pts)-1].Lon, Measured: true,
	}
	for i, p := range pts {
		l.Coords = append(l.Coords, []float64{p.Lon, p.Lat})
		if i == 0 {
			continue
		}
		l.DistanceM += DistanceM(pts[i-1].Lat, pts[i-1].Lon, p.Lat, p.Lon)
	}
	l.DurationS = int64(l.End.Sub(l.Start).Seconds())
	if l.DurationS > 0 {
		l.AvgKmh = (l.DistanceM / 1000) / (float64(l.DurationS) / 3600)
	}
	return l
}

// HumanDuration renders a silence in Arabic units for the map label.
func HumanDuration(seconds int64) string {
	switch {
	case seconds >= 86400:
		return strconv.FormatInt(seconds/86400, 10) + " يوم"
	case seconds >= 3600:
		return strconv.FormatInt(seconds/3600, 10) + " ساعة"
	default:
		return strconv.FormatInt(seconds/60, 10) + " دقيقة"
	}
}

// Package geo decides whether a vehicle is inside a zone the client drew.
//
// Two shapes, because those are the two a person can draw on a phone: a circle (centre and
// radius) and a polygon (a list of points). Nothing else is promised, and the evaluator is
// pure so it can be tested without a database, a map or a socket.
package geo

import "math"

// EarthRadiusM is the mean radius used for distance. Zone work is not surveying: a metre of
// error on a 200 m radius changes nothing a fleet manager would act on, and pretending
// otherwise would mean pretending to a precision the GPS itself does not have.
const EarthRadiusM = 6371000.0

// Point is a latitude and longitude in degrees.
type Point struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Zone is a named area a vehicle can be inside or outside of.
type Zone struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Kind   string  `json:"kind"` // "circle" or "polygon"
	Center Point   `json:"center"`
	Radius float64 `json:"radius_m"`
	Ring   []Point `json:"ring"`
}

// DistanceM is the great-circle distance between two points, in metres.
func DistanceM(a, b Point) float64 {
	lat1 := a.Lat * math.Pi / 180
	lat2 := b.Lat * math.Pi / 180
	dLat := lat2 - lat1
	dLon := (b.Lon - a.Lon) * math.Pi / 180
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * EarthRadiusM * math.Asin(math.Min(1, math.Sqrt(h)))
}

// Contains says whether a point is inside the zone.
//
// The circle test is a distance comparison. The polygon test is the usual ray cast, which
// treats a point exactly on an edge as inside by accident of rounding: that is acceptable
// because the caller never acts on a single boundary sample - see Evaluate.
func (z Zone) Contains(p Point) bool {
	switch z.Kind {
	case "circle":
		return DistanceM(z.Center, p) <= z.Radius
	case "polygon":
		return inRing(z.Ring, p)
	}
	return false
}

// inRing is the even-odd rule: a ray cast east from the point crosses the ring an odd number
// of times when the point is inside. It handles concave rings, which is what a person drawing
// around a district actually produces.
func inRing(ring []Point, p Point) bool {
	if len(ring) < 3 {
		return false
	}
	inside := false
	j := len(ring) - 1
	for i := 0; i < len(ring); i++ {
		yi, yj := ring[i].Lat, ring[j].Lat
		xi, xj := ring[i].Lon, ring[j].Lon
		if (yi > p.Lat) != (yj > p.Lat) {
			x := (xj-xi)*(p.Lat-yi)/(yj-yi) + xi
			if p.Lon < x {
				inside = !inside
			}
		}
		j = i
	}
	return inside
}

// HysteresisM is how far past the edge a vehicle must be before the state changes. Without it,
// a vehicle parked on a zone edge with normal GPS noise would produce an alert every few
// seconds, and the person reading them would stop reading them.
const HysteresisM = 50.0

// State is what the alert engine remembers per vehicle and zone.
type State struct {
	Inside bool
}

// Evaluate returns the new state and whether it changed in a way worth an alert.
//
// A vehicle enters when it is inside the zone and was outside; it leaves when it is outside by
// more than HysteresisM and was inside. The margin is applied to leaving only, because an
// arrival is the event people want promptly - and a false arrival costs one line, while a
// missed departure costs the whole reason the zone exists.
func Evaluate(z Zone, p Point, prev State) (State, bool) {
	inside := z.Contains(p)
	if inside == prev.Inside {
		return prev, false
	}
	if inside {
		return State{Inside: true}, true
	}
	// Leaving: only when clearly outside, so noise at the edge does not fire.
	if z.Kind == "circle" && DistanceM(z.Center, p) < z.Radius+HysteresisM {
		return prev, false
	}
	if z.Kind == "polygon" && distanceToRingM(z.Ring, p) < HysteresisM {
		return prev, false
	}
	return State{Inside: false}, true
}

// distanceToRingM is the shortest distance from a point to any edge of the ring, in metres.
// The metres are approximated locally: at the scale of a hysteresis margin a degree of
// longitude is shorter than a degree of latitude by cos(latitude), and ignoring that would
// make the margin about twice as wide as intended in this region.
func distanceToRingM(ring []Point, p Point) float64 {
	if len(ring) < 2 {
		return math.Inf(1)
	}
	best := math.Inf(1)
	mPerLat := 111320.0
	mPerLon := mPerLat * math.Cos(p.Lat*math.Pi/180)
	j := len(ring) - 1
	for i := 0; i < len(ring); i++ {
		a := Point{Lat: (ring[j].Lat - p.Lat) * mPerLat, Lon: (ring[j].Lon - p.Lon) * mPerLon}
		b := Point{Lat: (ring[i].Lat - p.Lat) * mPerLat, Lon: (ring[i].Lon - p.Lon) * mPerLon}
		if d := segmentDistance(a, b); d < best {
			best = d
		}
		j = i
	}
	return best
}

// segmentDistance is the distance from the origin to the segment ab, in the same plane units.
func segmentDistance(a, b Point) float64 {
	dx, dy := b.Lat-a.Lat, b.Lon-a.Lon
	if dx == 0 && dy == 0 {
		return math.Hypot(a.Lat, a.Lon)
	}
	t := -(a.Lat*dx + a.Lon*dy) / (dx*dx + dy*dy)
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return math.Hypot(a.Lat+t*dx, a.Lon+t*dy)
}

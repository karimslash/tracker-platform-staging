// Package ingest turns device HTTP reports into canonical positions.
//
// The OsmAnd protocol is what Traccar Client speaks: the phone posts its own device id
// and a handful of numbers as form fields. Everything here is validation and unit
// conversion, kept separate from HTTP so it can be tested without a socket.
package ingest

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// knotsToKmh converts the protocol's speed unit. OsmAnd reports knots; the platform
// stores kilometres per hour, and mixing the two is the classic 1.852x error.
const knotsToKmh = 1.852

// Limits that reject nonsense before it reaches the database.
const maxSpeedKmh = 1500

// Limits are the age rules, kept in a struct because the acceptable age is a property of
// the customer's route, not of the code: a truck that spends a week out of coverage is
// normal in the desert, and its backlog must still be accepted when it comes back.
type Limits struct {
	MaxAge        time.Duration
	MaxFutureSkew time.Duration
}

// DefaultLimits accepts a month of backlog and a day of clock skew. Thirty days covers a
// long haul with a device that buffers in flash; beyond that a point is more likely to be
// a wrong clock than a real drive, and an ancient point distorts the trail on the map.
func DefaultLimits() Limits {
	return Limits{MaxAge: 30 * 24 * time.Hour, MaxFutureSkew: 24 * time.Hour}
}

var (
	ErrBadRequest = errors.New("ingest: bad request")
	ErrNoDevice   = errors.New("ingest: missing device id")
)

// Reading is one validated report from a device, in platform units.
type Reading struct {
	DeviceID  string
	Lat       float64
	Lon       float64
	SpeedKmh  float64
	Course    float64
	Altitude  float64
	Accuracy  float64
	Battery   float64
	Timestamp int64 // unix seconds, UTC
}

func bad(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, args...))
}

func parseFloat(v url.Values, key string, required bool) (float64, bool, error) {
	raw := v.Get(key)
	if raw == "" {
		if required {
			return 0, false, bad("%s is required", key)
		}
		return 0, false, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false, bad("%s is not a number", key)
	}
	return f, true, nil
}

// ParseOsmAnd validates one report with the default limits. now is passed in so the clock
// checks are testable.
func ParseOsmAnd(v url.Values, now time.Time) (Reading, error) {
	return ParseOsmAndLimits(v, now, DefaultLimits())
}

// ParseOsmAndLimits validates one report against the given age limits.
func ParseOsmAndLimits(v url.Values, now time.Time, lim Limits) (Reading, error) {
	var r Reading

	id := v.Get("id")
	if id == "" {
		id = v.Get("deviceid")
	}
	if id == "" {
		return r, ErrNoDevice
	}
	if len(id) > 64 {
		return r, bad("id is longer than 64 bytes")
	}
	for _, c := range id {
		ok := c == '-' || c == '_' || c == '.' || c == ':' ||
			(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !ok {
			return r, bad("id contains a character that is not allowed")
		}
	}
	r.DeviceID = id

	lat, _, err := parseFloat(v, "lat", true)
	if err != nil {
		return r, err
	}
	lon, _, err := parseFloat(v, "lon", true)
	if err != nil {
		return r, err
	}
	if lat < -90 || lat > 90 {
		return r, bad("lat is outside -90..90")
	}
	if lon < -180 || lon > 180 {
		return r, bad("lon is outside -180..180")
	}
	// (0,0) is the Gulf of Guinea: no customer is there, so it means a device without a fix.
	if lat == 0 && lon == 0 {
		return r, bad("lat/lon is the null island, the device has no fix")
	}
	r.Lat, r.Lon = lat, lon

	if knots, ok, err := parseFloat(v, "speed", false); err != nil {
		return r, err
	} else if ok {
		r.SpeedKmh = knots * knotsToKmh
		if r.SpeedKmh < 0 || r.SpeedKmh > maxSpeedKmh {
			return r, bad("speed is outside 0..%d km/h", maxSpeedKmh)
		}
	}

	if course, ok, err := parseFloat(v, "bearing", false); err != nil {
		return r, err
	} else if ok {
		if course < 0 || course > 360 {
			return r, bad("bearing is outside 0..360")
		}
		r.Course = course
	}

	for key, dst := range map[string]*float64{"altitude": &r.Altitude, "accuracy": &r.Accuracy, "batt": &r.Battery} {
		if f, ok, err := parseFloat(v, key, false); err != nil {
			return r, err
		} else if ok {
			*dst = f
		}
	}
	if r.Battery < 0 || r.Battery > 100 {
		return r, bad("batt is outside 0..100")
	}
	if r.Accuracy < 0 || r.Accuracy > 100000 {
		return r, bad("accuracy is outside 0..100000")
	}

	r.Timestamp = now.Unix()
	if raw := v.Get("timestamp"); raw != "" {
		secs, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return r, bad("timestamp is not a whole number of seconds")
		}
		at := time.Unix(secs, 0).UTC()
		if at.After(now.Add(lim.MaxFutureSkew)) {
			return r, bad("timestamp is more than %s in the future", lim.MaxFutureSkew)
		}
		if at.Before(now.Add(-lim.MaxAge)) {
			return r, bad("timestamp is more than %s old", lim.MaxAge)
		}
		r.Timestamp = secs
	}
	return r, nil
}

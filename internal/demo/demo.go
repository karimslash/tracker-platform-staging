// Package demo writes synthetic positions for the demonstration trackers so the map has
// something to show before real devices are installed. It is deliberately narrow: it can only
// write rows for the six demo IMEIs, it says so in its own name, and it is off unless someone
// turns it on with DEMO_INGEST=on.
//
// The rule that matters: a synthetic point must never be mistaken for a real vehicle. That is
// why the devices carry a demo flag all the way to the screen, and why this package refuses
// any device that is not on its list rather than trusting its caller.
package demo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
)

// Interval is how often a synthetic position is written. Well under the ten-minute gap rule,
// so a demo trail is one continuous leg and never fabricates a gap.
const Interval = 30 * time.Second

// SpeedKmh is the speed the demo vehicles move at: city traffic, not a race track.
const SpeedKmh = 38.0

// ErrForeignDevice is returned when someone asks this package to write for a device that is
// not a demo device. It exists so that the refusal is a testable fact, not a comment.
var ErrForeignDevice = errors.New("demo: refusing to write for a device that is not a demo device")

// IsDemoIMEI is the single definition of "a demo device": the IMEI block reserved for them in
// deploy/devices.json. Nothing else in the product may invent its own rule.
func IsDemoIMEI(imei string) bool {
	return len(imei) == 15 && imei[:6] == "869999"
}

// LatLon is one point on the route.
type LatLon struct{ Lat, Lon float64 }

// DammamRoute is an approximate loop on the main roads of Dammam: north along King Saud Road,
// east across, south and back. It is a plausible drive, not a survey - the point is that the
// vehicle moves along streets at a believable speed instead of jumping around the city.
var DammamRoute = []LatLon{
	{26.4207, 50.0888},
	{26.4250, 50.0910},
	{26.4300, 50.0935},
	{26.4367, 50.0960},
	{26.4405, 50.1010},
	{26.4410, 50.1075},
	{26.4370, 50.1120},
	{26.4300, 50.1105},
	{26.4235, 50.1060},
	{26.4190, 50.0980},
}

// Bounds is the box the route must stay inside. A synthetic point outside it is a bug, and the
// tests use this to catch one.
var Bounds = struct{ MinLat, MaxLat, MinLon, MaxLon float64 }{
	MinLat: 26.400, MaxLat: 26.460, MinLon: 50.070, MaxLon: 50.130,
}

func metresBetween(a, b LatLon) float64 {
	const R = 6371000.0
	p1, p2 := a.Lat*math.Pi/180, b.Lat*math.Pi/180
	dp := p2 - p1
	dl := (b.Lon - a.Lon) * math.Pi / 180
	h := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * R * math.Asin(math.Sqrt(h))
}

// RouteLength is the length of the loop in metres.
func RouteLength(route []LatLon) float64 {
	total := 0.0
	for i := 0; i < len(route); i++ {
		total += metresBetween(route[i], route[(i+1)%len(route)])
	}
	return total
}

// PositionAt returns where the demo vehicle is at a given moment. It is a pure function of
// time, so a restart resumes on the same road instead of teleporting, and two instances
// ticking at once would agree.
//
// The vehicle goes forward along the loop and then back, rather than jumping from the end to
// the start: a ping-pong keeps every step continuous, so the trail never contains a jump that
// the gap logic would have to explain.
func PositionAt(t time.Time, route []LatLon) LatLon {
	if len(route) < 2 {
		return LatLon{}
	}
	length := RouteLength(route)
	if length == 0 {
		return route[0]
	}
	travelled := (SpeedKmh / 3.6) * float64(t.Unix()%int64(2*length/(SpeedKmh/3.6)))
	// Ping-pong: fold the distance back when it passes the end of the loop.
	for travelled > length {
		travelled = 2*length - travelled
	}
	for i := 0; i < len(route); i++ {
		next := route[(i+1)%len(route)]
		seg := metresBetween(route[i], next)
		if travelled <= seg || i == len(route)-1 {
			if seg == 0 {
				return route[i]
			}
			f := travelled / seg
			return LatLon{Lat: route[i].Lat + (next.Lat-route[i].Lat)*f, Lon: route[i].Lon + (next.Lon-route[i].Lon)*f}
		}
		travelled -= seg
	}
	return route[0]
}

// Writer fills the demo devices with positions. It holds no state of its own: the position is
// derived from the clock, so a missed tick leaves no hole in the maths.
type Writer struct {
	Store store.Store
	Log   *slog.Logger
	Now   func() time.Time
	Route []LatLon
	// Devices is the allowlist, taken from the registry at start. Anything not in here is
	// refused, whatever the caller passes.
	Devices []protocol.Device
}

// WriteOnce writes one position per demo device. It returns the devices it wrote for.
func (w *Writer) WriteOnce(ctx context.Context) ([]string, error) {
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	at := now()
	p := PositionAt(at, w.route())
	written := make([]string, 0, len(w.Devices))
	for _, d := range w.Devices {
		if !IsDemoIMEI(d.IMEI) || !d.Demo {
			return written, fmt.Errorf("%w: %s", ErrForeignDevice, d.IMEI)
		}
		pos := protocol.Position{
			Protocol:  "demo",
			DeviceID:  d.IMEI,
			Lat:       p.Lat,
			Lon:       p.Lon,
			SpeedKmh:  SpeedKmh,
			Valid:     true,
			Timestamp: at.Unix(),
		}
		if err := w.Store.SavePosition(ctx, pos, d); err != nil {
			return written, err
		}
		written = append(written, d.IMEI)
	}
	return written, nil
}

func (w *Writer) route() []LatLon {
	if len(w.Route) > 0 {
		return w.Route
	}
	return DammamRoute
}

// Run writes a position every Interval until the context is cancelled.
func (w *Writer) Run(ctx context.Context) {
	tick := time.NewTicker(Interval)
	defer tick.Stop()
	if ids, err := w.WriteOnce(ctx); err != nil {
		w.Log.Warn("demo ingest first write", "err", err)
	} else {
		w.Log.Info("demo ingest started", "devices", ids, "interval", Interval.String())
	}
	for {
		select {
		case <-ctx.Done():
			w.Log.Info("demo ingest stopped")
			return
		case <-tick.C:
			if ids, err := w.WriteOnce(ctx); err != nil {
				w.Log.Warn("demo ingest write", "err", err, "devices", ids)
			}
		}
	}
}

// Enabled reads the flag. Off unless it is explicitly turned on: a synthetic point appearing
// because an environment variable was missing would be the worst kind of surprise.
func Enabled(v string) bool {
	switch v {
	case "on", "ON", "true", "1", "yes":
		return true
	}
	return false
}

// DevicesFrom picks the demo devices out of the registry. It refuses a device that is flagged
// demo but sits outside the demo IMEI block, because that combination would put synthetic
// points on a real tracker.
func DevicesFrom(all []protocol.Device) ([]protocol.Device, error) {
	out := make([]protocol.Device, 0, 6)
	for _, d := range all {
		if !d.Demo {
			continue
		}
		if !IsDemoIMEI(d.IMEI) {
			return nil, fmt.Errorf("%w: %s is flagged demo but is not in the demo IMEI block", ErrForeignDevice, d.IMEI)
		}
		out = append(out, d)
	}
	return out, nil
}

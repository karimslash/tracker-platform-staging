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

// RouteLabel is written into every synthetic row as its protocol, and it names the build of
// the route the row belongs to. It exists because a route change is a code change: without a
// label, the old route's rows stay in the database and get drawn as part of the new trail,
// which looks like a vehicle driving through buildings. Rows carrying an older label are
// removed when the writer starts (see PurgeStale).
const RouteLabel = "demo/v2"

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

// DammamRoute follows the real geometry of شارع الملك سعود بن عبدالعزيز in Dammam, taken from
// OpenStreetMap and sampled about every 200 metres. A synthetic vehicle drives up this street
// and back (the ping-pong in PositionAt), so every point sits on a road a person could point
// at on the map instead of cutting across blocks.
//
// Source: OpenStreetMap way "شارع الملك سعود بن عبدالعزيز", Overpass API, fetched 2026-12-19.
var DammamRoute = []LatLon{
	{26.436371, 50.130727},
	{26.438084, 50.128054},
	{26.439454, 50.125897},
	{26.440661, 50.123992},
	{26.441955, 50.121971},
	{26.442314, 50.119927},
	{26.442317, 50.116813},
	{26.442305, 50.114568},
	{26.442287, 50.112314},
	{26.442295, 50.109690},
	{26.442305, 50.106821},
	{26.442553, 50.104705},
	{26.442564, 50.102415},
	{26.442772, 50.100059},
	{26.443209, 50.097757},
	{26.443438, 50.095410},
	{26.443285, 50.093171},
	{26.443082, 50.090811},
	{26.442927, 50.088558},
	{26.442740, 50.086305},
	{26.442513, 50.083956},
	{26.442344, 50.081698},
	{26.442152, 50.079378},
	{26.441962, 50.077039},
	{26.441635, 50.073446},
	{26.441427, 50.070840},
	{26.441207, 50.068335},
	{26.441010, 50.066107},
	{26.440603, 50.060640},
	{26.440419, 50.058254},
	{26.440239, 50.056177},
	{26.439972, 50.054126},
	{26.439241, 50.052129},
	{26.438004, 50.050449},
}

// Bounds is the box the route must stay inside. A synthetic point outside it is a bug, and the
// tests use this to catch one.
var Bounds = struct{ MinLat, MaxLat, MinLon, MaxLon float64 }{
	MinLat: 26.430, MaxLat: 26.450, MinLon: 50.040, MaxLon: 50.140,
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
	// Observe, when set, is called after a position is stored. It is how the demo fleet reaches
	// the same alert rule a real device does: without it the demo drives all day and produces
	// no alerts, which reads on the screen as a broken feature rather than a quiet fleet.
	Observe func(ctx context.Context, d protocol.Device, p protocol.Position)
}

// spacing is how far apart the demo vehicles sit on the shared route. The route is drawn over
// time, so a device's place in the list becomes a shift of its clock: without it all six report
// the same coordinate and the fleet is one dot with six plates on the map.
const spacing = 40 * time.Second

// WriteOnce writes one position per demo device. It returns the devices it wrote for.
func (w *Writer) WriteOnce(ctx context.Context) ([]string, error) {
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	at := now()
	written := make([]string, 0, len(w.Devices))
	for i, d := range w.Devices {
		if !IsDemoIMEI(d.IMEI) || !d.Demo {
			return written, fmt.Errorf("%w: %s", ErrForeignDevice, d.IMEI)
		}
		p := PositionAt(at.Add(-time.Duration(i)*spacing), w.route())
		pos := protocol.Position{
			Protocol:  RouteLabel,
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
		if w.Observe != nil {
			w.Observe(ctx, d, pos)
		}
		written = append(written, d.IMEI)
	}
	return written, nil
}

// PurgeStale deletes synthetic rows left by an older route build, so the trail on the map is
// always the route the running code describes. Rows written by the current build are kept,
// because a plain restart must not blank the map. It refuses to name any IMEI outside the
// demo block, the same rule WriteOnce follows.
func (w *Writer) PurgeStale(ctx context.Context) (int64, error) {
	imeis := make([]string, 0, len(w.Devices))
	for _, d := range w.Devices {
		if !IsDemoIMEI(d.IMEI) || !d.Demo {
			return 0, fmt.Errorf("%w: %s", ErrForeignDevice, d.IMEI)
		}
		imeis = append(imeis, d.IMEI)
	}
	return w.Store.PurgeDemoPositions(ctx, imeis, RouteLabel)
}

func (w *Writer) route() []LatLon {
	if len(w.Route) > 0 {
		return w.Route
	}
	return DammamRoute
}

// Run writes a position every Interval until the context is cancelled. The stale-row purge
// is retried on each tick until storage is reachable: the process opens its port before the
// database wakes, so the first attempt usually comes too early.
func (w *Writer) Run(ctx context.Context) {
	tick := time.NewTicker(Interval)
	defer tick.Stop()
	purged := false
	started := false
	for {
		if !purged {
			if n, err := w.PurgeStale(ctx); err != nil {
				w.Log.Debug("demo ingest purge deferred", "err", err)
			} else {
				purged = true
				if n > 0 {
					w.Log.Warn("demo ingest removed synthetic rows from an older route", "rows", n)
				}
			}
		}
		if ids, err := w.WriteOnce(ctx); err != nil {
			w.Log.Warn("demo ingest write", "err", err, "devices", ids)
		} else if !started {
			started = true
			w.Log.Info("demo ingest started", "devices", ids, "interval", Interval.String(), "route", RouteLabel)
		}
		select {
		case <-ctx.Done():
			w.Log.Info("demo ingest stopped")
			return
		case <-tick.C:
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

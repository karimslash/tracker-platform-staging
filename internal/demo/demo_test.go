package demo

import (
	"context"
	"io"
	"log/slog"
	"math"
	"testing"
	"time"

	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
	"github.com/karim/tracker/internal/trip"
)

func demoDevices() []protocol.Device {
	return []protocol.Device{
		{IMEI: "869999000000101", Plate: "TRK-1", Demo: true, Company: "demo", Group: "dammam"},
		{IMEI: "869999000000102", Plate: "TRK-2", Demo: true, Company: "demo", Group: "dammam"},
	}
}

func newWriter(t *testing.T, now time.Time, devices []protocol.Device) (*Writer, *store.Memory) {
	t.Helper()
	mem := &store.Memory{}
	return &Writer{
		Store:   mem,
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:     func() time.Time { return now },
		Devices: devices,
	}, mem
}

// The flag is off unless someone turns it on. A synthetic point appearing because an
// environment variable was missing would be the worst kind of surprise.
func TestEnabledIsOffByDefault(t *testing.T) {
	for _, v := range []string{"", "off", "false", "0", "no", "ON ", "maybe"} {
		if Enabled(v) {
			t.Fatalf("Enabled(%q) = true, want false", v)
		}
	}
	for _, v := range []string{"on", "true", "1", "yes"} {
		if !Enabled(v) {
			t.Fatalf("Enabled(%q) = false, want true", v)
		}
	}
}

// The demo writer may only ever touch demo devices. A real tracker in the registry must come
// out of a run with no rows at all, however the writer is called.
func TestDemoWriterNeverTouchesARealDevice(t *testing.T) {
	real := protocol.Device{IMEI: "201032188309001", ID: "karim-phone", Plate: "PHONE-1", Company: "karim"}
	mixed := append(demoDevices(), real)

	// Only the demo devices are handed to the writer, which is how main wires it.
	devices, err := DevicesFrom(mixed)
	if err != nil {
		t.Fatalf("DevicesFrom: %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("picked %d demo devices, want 2", len(devices))
	}
	w, mem := newWriter(t, time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC), devices)
	if _, err := w.WriteOnce(context.Background()); err != nil {
		t.Fatalf("WriteOnce: %v", err)
	}
	for _, p := range mem.Positions {
		if p.DeviceID == "karim-phone" || p.DeviceID == "201032188309001" {
			t.Fatalf("the demo writer wrote a row for a real device: %+v", p)
		}
	}
	if got := len(mem.Positions); got != 2 {
		t.Fatalf("wrote %d rows, want 2 (one per demo device)", got)
	}

	// And if a caller ignores the allowlist and passes a real device anyway, it is refused.
	w2, mem2 := newWriter(t, time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC), []protocol.Device{real})
	if _, err := w2.WriteOnce(context.Background()); err == nil {
		t.Fatal("WriteOnce accepted a real device")
	}
	if len(mem2.Positions) != 0 {
		t.Fatalf("a refused write still stored %d rows", len(mem2.Positions))
	}
}

// A device flagged demo but sitting outside the demo IMEI block would put synthetic points on
// a real tracker, so the registry check refuses that combination.
func TestDevicesFromRefusesDemoFlagOutsideTheDemoBlock(t *testing.T) {
	bad := []protocol.Device{{IMEI: "201032188309001", Demo: true, Company: "karim"}}
	if _, err := DevicesFrom(bad); err == nil {
		t.Fatal("a real IMEI flagged demo was accepted")
	}
	plain := []protocol.Device{{IMEI: "869999000000101"}} // demo block, but not flagged
	if got, err := DevicesFrom(plain); err != nil || len(got) != 0 {
		t.Fatalf("an unflagged device was picked: %v %v", got, err)
	}
}

// The route must be plausible for Dammam: inside the city box, moving, at a believable speed,
// with steps that never exceed what the gap rule would call a silence.
func TestRouteIsPlausibleAndContinuous(t *testing.T) {
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	prev := PositionAt(start, DammamRoute)
	if prev.Lat < Bounds.MinLat || prev.Lat > Bounds.MaxLat || prev.Lon < Bounds.MinLon || prev.Lon > Bounds.MaxLon {
		t.Fatalf("start position %+v is outside the Dammam box", prev)
	}
	maxStep := 0.0
	for i := 1; i <= 240; i++ {
		at := start.Add(time.Duration(i) * Interval)
		p := PositionAt(at, DammamRoute)
		if p.Lat < Bounds.MinLat || p.Lat > Bounds.MaxLat || p.Lon < Bounds.MinLon || p.Lon > Bounds.MaxLon {
			t.Fatalf("step %d left the Dammam box: %+v", i, p)
		}
		step := metresBetween(prev, p)
		if step > maxStep {
			maxStep = step
		}
		// 30 seconds at 38 km/h is about 317 m; anything near a kilometre would be a jump.
		if step > 400 {
			t.Fatalf("step %d moved %.0f m in %s, which is a jump, not a drive", i, step, Interval)
		}
		prev = p
	}
	if maxStep < 100 {
		t.Fatalf("the vehicle barely moved: largest step %.0f m", maxStep)
	}
}

// The demo data must obey the same gap rule as real data: thirty-second steps cannot create a
// gap, so a demo trip is one continuous leg with nothing hidden.
func TestDemoTripHasNoFabricatedGaps(t *testing.T) {
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	points := make([]trip.Point, 0, 40)
	for i := 0; i < 40; i++ {
		at := start.Add(time.Duration(i) * Interval)
		p := PositionAt(at, DammamRoute)
		points = append(points, trip.Point{Lat: p.Lat, Lon: p.Lon, At: at, SpeedKmh: SpeedKmh})
	}
	built := trip.Build(points, 10*time.Minute)
	if len(built.Gaps) != 0 {
		t.Fatalf("demo data produced %d gaps, want none", len(built.Gaps))
	}
	if built.MeasuredM <= 0 {
		t.Fatal("demo data produced no measured distance")
	}
	// A 19.5-minute window at 38 km/h is roughly 12 km; wildly more means the route jumps.
	if built.MeasuredM > 20000 {
		t.Fatalf("measured %.0f m in %d points, which is too far for the route", built.MeasuredM, len(points))
	}
	if math.IsNaN(built.AvgKmh) || built.AvgKmh <= 0 || built.AvgKmh > 80 {
		t.Fatalf("average speed %.1f km/h is not plausible", built.AvgKmh)
	}
}

// Two writers reading the same clock must agree, and a restart must resume on the road rather
// than somewhere new.
func TestPositionIsAFunctionOfTimeOnly(t *testing.T) {
	at := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	a := PositionAt(at, DammamRoute)
	b := PositionAt(at, DammamRoute)
	if a != b {
		t.Fatalf("two calls at the same instant disagree: %+v vs %+v", a, b)
	}
	later := PositionAt(at.Add(Interval), DammamRoute)
	if later == a {
		t.Fatal("the vehicle did not move in thirty seconds")
	}
}

// Changing the route is a code change, and rows from the previous route must not stay in the
// database to be drawn as part of the new trail: on the real map they read as a vehicle
// driving straight through buildings, and they inflate the measured distance above the speed
// the generator claims. Rows written by the current build are kept, so a restart does not
// blank the map.
func TestPurgeRemovesOnlyRowsFromAnOlderRoute(t *testing.T) {
	at := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	w, mem := newWriter(t, at, demoDevices())

	old := protocol.Position{Protocol: "demo", DeviceID: "869999000000101", Lat: 26.4310, Lon: 50.0938, Timestamp: at.Add(-5 * time.Minute).Unix()}
	current := protocol.Position{Protocol: RouteLabel, DeviceID: "869999000000101", Lat: 26.4433, Lon: 50.0962, Timestamp: at.Add(-time.Minute).Unix()}
	realDevice := protocol.Position{Protocol: "teltonika", DeviceID: "karim-phone", Lat: 26.44, Lon: 50.09, Timestamp: at.Unix()}
	for _, p := range []protocol.Position{old, current, realDevice} {
		if err := mem.SavePosition(context.Background(), p, protocol.Device{IMEI: p.DeviceID}); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	removed, err := w.PurgeStale(context.Background())
	if err != nil {
		t.Fatalf("PurgeStale: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed %d rows, want 1 (the row from the older route)", removed)
	}
	var realStillThere bool
	for _, p := range mem.Positions {
		if p.Protocol == "demo" && p.DeviceID == "869999000000101" {
			t.Fatal("a row from the older route survived the purge")
		}
		if p.DeviceID == "karim-phone" {
			realStillThere = true
		}
	}
	if !realStillThere {
		t.Fatal("the purge deleted a real device's history")
	}
	if got := len(mem.Positions); got != 2 {
		t.Fatalf("%d rows left, want 2 (the current route's row and the real device's row)", got)
	}
}

// The purge names IMEIs in a DELETE, so it must refuse a device outside the demo block even
// when a caller hands it one. A wrong IMEI here would delete a real tracker's history.
func TestPurgeRefusesADeviceOutsideTheDemoBlock(t *testing.T) {
	at := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	real := protocol.Device{IMEI: "201032188309001", ID: "karim-phone", Plate: "PHONE-1", Company: "karim"}
	w, mem := newWriter(t, at, []protocol.Device{real})
	if err := mem.SavePosition(context.Background(), protocol.Position{Protocol: "demo", DeviceID: "201032188309001", Timestamp: at.Unix()}, real); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if _, err := w.PurgeStale(context.Background()); err == nil {
		t.Fatal("PurgeStale accepted a device outside the demo IMEI block")
	}
	if len(mem.Positions) != 1 {
		t.Fatalf("a refused purge still deleted rows: %d left", len(mem.Positions))
	}
}

// Six vehicles on one route, not one dot with six plates.
func TestDemoVehiclesAreNotTheSameDot(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	w, mem := newWriter(t, now, demoDevices())
	if _, err := w.WriteOnce(context.Background()); err != nil {
		t.Fatalf("write: %v", err)
	}
	positions := mem.Recent(10)
	if len(positions) != 2 {
		t.Fatalf("got %d positions, want one per device", len(positions))
	}
	seen := map[string]protocol.Position{}
	for _, p := range positions {
		seen[p.DeviceID] = p
	}
	a, b := seen["869999000000101"], seen["869999000000102"]
	if a.Lat == b.Lat && a.Lon == b.Lon {
		t.Fatal("both demo vehicles reported the same coordinate: the fleet is one dot")
	}
	if d := trip.DistanceM(a.Lat, a.Lon, b.Lat, b.Lon); d < 50 {
		t.Fatalf("vehicles are %.0f m apart, want them spread along the route", d)
	}
}

// The demo fleet has to reach the alert rule, or a zone drawn on the live demo never fires.
func TestDemoPositionsReachTheObserver(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	w, _ := newWriter(t, now, demoDevices())
	var seen []string
	w.Observe = func(_ context.Context, d protocol.Device, p protocol.Position) {
		seen = append(seen, d.IMEI)
	}
	if _, err := w.WriteOnce(context.Background()); err != nil {
		t.Fatalf("write: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("observer called %d times, want once per device: %v", len(seen), seen)
	}
}

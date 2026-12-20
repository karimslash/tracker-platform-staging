package alert

import (
	"context"
	"testing"
	"time"

	"github.com/karim/tracker/internal/geo"
)

var depot = geo.Zone{
	ID: "z-depot", Name: "المستودع", Kind: "circle",
	Center: geo.Point{Lat: 24.7150, Lon: 46.6750}, Radius: 400,
}

var inside = geo.Point{Lat: 24.7150, Lon: 46.6750}
var outside = geo.Point{Lat: 24.7400, Lon: 46.6750} // about 2.8 km north

func fixedEngine() *Engine {
	e := NewEngine()
	e.SetClock(func() time.Time { return time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC) })
	return e
}

func TestObserveReportsOneArrivalNotOnePerSample(t *testing.T) {
	e := fixedEngine()
	zones := []geo.Zone{depot}

	if got := e.Observe("dev-1", outside, zones); len(got) != 0 {
		t.Fatalf("an alert came from a vehicle that was already outside: %+v", got)
	}
	got := e.Observe("dev-1", inside, zones)
	if len(got) != 1 || got[0].Kind != KindEnter || got[0].ZoneName != "المستودع" {
		t.Fatalf("arrival = %+v, want one zone_enter", got)
	}
	// Ten more samples inside must be silent: an alert per sample is noise, not a signal.
	for i := 0; i < 10; i++ {
		if extra := e.Observe("dev-1", inside, zones); len(extra) != 0 {
			t.Fatalf("sample %d inside the zone fired %+v", i, extra)
		}
	}
}

func TestObserveReportsDeparture(t *testing.T) {
	e := fixedEngine()
	zones := []geo.Zone{depot}
	e.Observe("dev-1", inside, zones)
	got := e.Observe("dev-1", outside, zones)
	if len(got) != 1 || got[0].Kind != KindExit {
		t.Fatalf("departure = %+v, want one zone_exit", got)
	}
	if got[0].At.UTC() != time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC) {
		t.Fatalf("alert time = %v, want the engine clock", got[0].At)
	}
}

func TestEachDeviceHasItsOwnState(t *testing.T) {
	e := fixedEngine()
	zones := []geo.Zone{depot}
	if got := e.Observe("dev-1", inside, zones); len(got) != 1 {
		t.Fatalf("first device arrival = %+v", got)
	}
	// A second vehicle arriving is its own arrival, not suppressed by the first.
	if got := e.Observe("dev-2", inside, zones); len(got) != 1 {
		t.Fatalf("second device arrival = %+v, want its own alert", got)
	}
}

func TestNoZonesMeansNoAlerts(t *testing.T) {
	e := fixedEngine()
	if got := e.Observe("dev-1", inside, nil); got != nil {
		t.Fatalf("alerts with no zones: %+v", got)
	}
}

func TestForgetClearsOneDeviceOnly(t *testing.T) {
	e := fixedEngine()
	zones := []geo.Zone{depot}
	e.Observe("dev-1", inside, zones)
	e.Observe("dev-2", inside, zones)
	e.Forget("dev-1")
	// dev-1 forgot it was inside, so being inside again is an arrival.
	if got := e.Observe("dev-1", inside, zones); len(got) != 1 {
		t.Fatalf("after Forget, arrival = %+v, want one alert", got)
	}
	// dev-2 kept its state, so it stays silent.
	if got := e.Observe("dev-2", inside, zones); len(got) != 0 {
		t.Fatalf("Forget of one device disturbed another: %+v", got)
	}
}

func TestMemoryStoreKeepsCompaniesApart(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	if err := m.CreateZone(ctx, "karim", "admin", depot); err != nil {
		t.Fatalf("create: %v", err)
	}
	other := geo.Zone{ID: "z-other", Name: "آخر", Kind: "circle"}
	if err := m.CreateZone(ctx, "other", "admin", other); err != nil {
		t.Fatalf("create: %v", err)
	}
	zones, err := m.Zones(ctx, "karim")
	if err != nil {
		t.Fatalf("zones: %v", err)
	}
	if len(zones) != 1 || zones[0].ID != "z-depot" {
		t.Fatalf("karim sees %+v, want only his zone", zones)
	}
	// One company cannot delete another's zone, and learns nothing by trying.
	if err := m.DeleteZone(ctx, "karim", "z-other"); err != ErrNoZone {
		t.Fatalf("deleting another company's zone = %v, want ErrNoZone", err)
	}
	if zones, _ := m.Zones(ctx, "other"); len(zones) != 1 {
		t.Fatal("the other company's zone disappeared")
	}
}

func TestMemoryStoreAlertsAreNewestFirstAndScoped(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	for i := 0; i < 3; i++ {
		_ = m.SaveAlert(ctx, Alert{Company: "karim", Device: "dev-1", Kind: KindEnter})
	}
	_ = m.SaveAlert(ctx, Alert{Company: "other", Device: "dev-9", Kind: KindEnter})
	got, err := m.Alerts(ctx, "karim", 2)
	if err != nil {
		t.Fatalf("alerts: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d alerts, want the limit of 2", len(got))
	}
	for _, a := range got {
		if a.Company != "karim" {
			t.Fatalf("another company's alert leaked: %+v", a)
		}
	}
	if got[0].ID < got[1].ID {
		t.Fatal("alerts are oldest first; the screen reads newest first")
	}
}

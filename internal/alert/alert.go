// Package alert turns a stream of positions into the events a person needs to see: a vehicle
// left the depot, a vehicle arrived at the customer site.
//
// The rules of "is this point inside this zone" live in internal/geo, so they are tested
// without a database. What lives here is the memory the rules need: the last state of every
// vehicle in every zone, and the fact that an alert is written once, not once per sample.
package alert

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/karim/tracker/internal/geo"
)

// Kind is what happened. Two values, because those are the two things a zone can tell you.
const (
	KindEnter = "zone_enter"
	KindExit  = "zone_exit"
)

// Alert is one row a person reads.
type Alert struct {
	ID       int64     `json:"id"`
	Company  string    `json:"company"`
	Device   string    `json:"device"`
	Kind     string    `json:"kind"`
	ZoneID   string    `json:"zone_id"`
	ZoneName string    `json:"zone_name"`
	At       time.Time `json:"at"`
	Lat      float64   `json:"lat"`
	Lon      float64   `json:"lon"`
	// Seen is the company's shared answer, not one person's: the schema has one flag per
	// alert, so whoever clears it clears it for the shift. Per-person receipts would need a
	// second table, and until one exists the screen says "seen" rather than "seen by".
	Seen bool `json:"seen"`
	// Plate is filled by the reader from the device registry. It is a display name, not part
	// of what happened, so it is never stored on the row and never trusted from a request.
	Plate string `json:"plate,omitempty"`
}

// Store is what the engine and the screens need from storage. Zones are read per company and
// alerts are appended; nothing here can widen a scope, because the caller decides the company.
type Store interface {
	Zones(ctx context.Context, company string) ([]geo.Zone, error)
	CreateZone(ctx context.Context, company, createdBy string, z geo.Zone) error
	DeleteZone(ctx context.Context, company, id string) error
	SaveAlert(ctx context.Context, a Alert) error
	Alerts(ctx context.Context, company string, limit int) ([]Alert, error)
	// MarkSeen marks one alert as seen. devices is the set of devices the caller may see: an
	// alert about a device outside it is not theirs to change, and the answer is the same as
	// for an alert that does not exist.
	MarkSeen(ctx context.Context, company string, id int64, devices []string) (bool, error)
	// MarkAllSeen marks every unseen alert of those devices in the company and reports how
	// many rows changed.
	MarkAllSeen(ctx context.Context, company string, devices []string) (int64, error)
}

// Engine keeps the last state per vehicle and zone and reports changes.
//
// The state is in memory and that is a deliberate choice: it is rebuilt from the next position
// after a restart, and the cost of being wrong is one missing alert at a restart, not a wrong
// one. Persisting it would mean a write on every sample for every zone, which this product does
// not need and could not afford on a free database.
type Engine struct {
	mu    sync.Mutex
	state map[string]geo.State
	now   func() time.Time
}

// NewEngine returns an engine with an empty memory.
func NewEngine() *Engine {
	return &Engine{state: map[string]geo.State{}, now: time.Now}
}

// SetClock lets tests pin the time an alert is stamped with.
func (e *Engine) SetClock(f func() time.Time) { e.now = f }

func key(device, zone string) string { return device + "\x00" + zone }

// Observe evaluates one position against the zones and returns the alerts it created. The
// caller writes them; the engine does not touch storage, so it can be tested with none.
//
// A device that is outside every zone still gets its state updated: the first sample inside a
// zone must be an arrival, and that only works if "was outside" was recorded earlier.
func (e *Engine) Observe(device string, p geo.Point, zones []geo.Zone) []Alert {
	if len(zones) == 0 {
		return nil
	}
	at := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Alert
	// Sorted so two zones drawn around the same place always report in the same order.
	sorted := make([]geo.Zone, len(zones))
	copy(sorted, zones)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	for _, z := range sorted {
		k := key(device, z.ID)
		prev := e.state[k]
		next, changed := geo.Evaluate(z, p, prev)
		e.state[k] = next
		if !changed {
			continue
		}
		kind := KindExit
		if next.Inside {
			kind = KindEnter
		}
		out = append(out, Alert{
			Device: device, Kind: kind, ZoneID: z.ID, ZoneName: z.Name,
			At: at, Lat: p.Lat, Lon: p.Lon,
		})
	}
	return out
}

// Forget drops a device's state, for a device that was removed: without it the map would keep
// one entry per device per zone for the life of the process.
func (e *Engine) Forget(device string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	prefix := device + "\x00"
	for k := range e.state {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			delete(e.state, k)
		}
	}
}

// Memory is a Store for tests and for the file-backed mode, which has no zones table. It keeps
// everything in one mutex: it is a test double, not a database.
type Memory struct {
	mu     sync.Mutex
	zones  map[string]geo.Zone // id -> zone
	owner  map[string]string   // id -> company
	alerts []Alert
	nextID int64
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{zones: map[string]geo.Zone{}, owner: map[string]string{}}
}

func (m *Memory) Zones(_ context.Context, company string) ([]geo.Zone, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []geo.Zone{}
	for id, z := range m.zones {
		if m.owner[id] == company {
			out = append(out, z)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *Memory) CreateZone(_ context.Context, company, _ string, z geo.Zone) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.zones[z.ID] = z
	m.owner[z.ID] = company
	return nil
}

func (m *Memory) DeleteZone(_ context.Context, company, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.owner[id] != company {
		return ErrNoZone
	}
	delete(m.zones, id)
	delete(m.owner, id)
	return nil
}

func (m *Memory) SaveAlert(_ context.Context, a Alert) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	a.ID = m.nextID
	m.alerts = append(m.alerts, a)
	return nil
}

func (m *Memory) Alerts(_ context.Context, company string, limit int) ([]Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Alert{}
	for i := len(m.alerts) - 1; i >= 0 && len(out) < limit; i-- {
		if m.alerts[i].Company == company {
			out = append(out, m.alerts[i])
		}
	}
	return out, nil
}

func (m *Memory) MarkSeen(_ context.Context, company string, id int64, devices []string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.alerts {
		a := &m.alerts[i]
		if a.ID != id || a.Company != company || !inDevices(devices, a.Device) {
			continue
		}
		a.Seen = true
		return true, nil
	}
	return false, nil
}

func (m *Memory) MarkAllSeen(_ context.Context, company string, devices []string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for i := range m.alerts {
		a := &m.alerts[i]
		if a.Company != company || a.Seen || !inDevices(devices, a.Device) {
			continue
		}
		a.Seen = true
		n++
	}
	return n, nil
}

// inDevices answers whether a device is inside the set the caller may act on. An empty set
// matches nothing on purpose: a caller whose visible devices could not be worked out gets no
// rows, never every row.
func inDevices(devices []string, id string) bool {
	for _, d := range devices {
		if d == id {
			return true
		}
	}
	return false
}

// ErrNoZone is returned when a zone is not there, or is not the caller's. The two are one
// answer on purpose: whether another company has a zone with that id is not the caller's
// business.
var ErrNoZone = errorString("alert: no such zone")

type errorString string

func (e errorString) Error() string { return string(e) }

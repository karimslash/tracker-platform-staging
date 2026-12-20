package protocol

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync"
)

// Device is a tracker we are willing to accept data from. Anything not in the registry
// is refused at login: an unknown IMEI is either a typo or an impersonation attempt.
//
// ID is the name an HTTP device uses for itself (Traccar Client sends whatever string the
// user typed). IMEI stays the hardware identity for TCP protocols. A device can carry both.
type Device struct {
	IMEI  string `json:"imei"`
	ID    string `json:"id,omitempty"`
	Plate string `json:"plate"`
	Model string `json:"model"`
	Owner string `json:"owner"`
	// Company and Group are what permissions are scoped to. Owner is a display name and
	// nothing else: two fleets can share an owner string and must not share visibility.
	// Demo marks a synthetic device. It travels to the screen so nobody mistakes a demo
	// point for a real vehicle.
	Demo    bool   `json:"demo,omitempty"`
	Company string `json:"company,omitempty"`
	Group   string `json:"group,omitempty"`
}

type Registry struct {
	mu      sync.RWMutex
	devices map[string]Device
}

func NewRegistry() *Registry {
	return &Registry{devices: map[string]Device{}}
}

// Add indexes the device under both identities, so a TCP login and an HTTP report from
// the same unit resolve to one record.
// Key is the identifier the rest of the product uses for this device: the name an HTTP
// device reports under when it has one, and the IMEI otherwise. It exists so that the panel,
// the endpoints and the scope check cannot disagree about which string names a device - a
// disagreement there is invisible until a role signs in and sees nothing.
func (d Device) Key() string {
	if d.ID != "" {
		return d.ID
	}
	return d.IMEI
}

func (r *Registry) Add(d Device) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d.IMEI != "" {
		r.devices[d.IMEI] = d
	}
	if d.ID != "" {
		r.devices[d.ID] = d
	}
}

func (r *Registry) Get(imei string) (Device, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.devices[imei]
	return d, ok
}

// All lists each device once, keyed by IMEI, for endpoints that report on every device.
func (r *Registry) All() []Device {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := map[string]bool{}
	out := make([]Device, 0, len(r.devices))
	for _, d := range r.devices {
		key := d.IMEI
		if key == "" {
			key = d.ID
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, d)
	}
	// A map has no order, so without this the fleet is listed in a different order on every
	// request. A list that reshuffles when you reload it reads as a defect, and it makes a
	// screenshot impossible to compare with the next one.
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// Len is the number of devices, not the number of index entries. A device with both an IMEI
// and an id is indexed twice so it resolves under either name; counting the map would report
// ten devices for six trackers, and a log line that overstates the fleet is a log line nobody
// can trust.
func (r *Registry) Len() int {
	return len(r.All())
}

// Reset replaces the whole index. It exists because the database, not this map, is the
// record: the registry is a copy of it, rebuilt at boot and after a change.
func (r *Registry) Reset(devices []Device) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.devices = map[string]Device{}
	for _, d := range devices {
		if d.IMEI != "" {
			r.devices[d.IMEI] = d
		}
		if d.ID != "" {
			r.devices[d.ID] = d
		}
	}
}

// LoadRegistry reads the device list. The file is plain JSON so a new device is a
// line of configuration, not a code change.
func LoadRegistry(path string) (*Registry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	var list []Device
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	r := NewRegistry()
	for _, d := range list {
		if len(d.IMEI) != 15 {
			return nil, fmt.Errorf("registry: imei %q is not 15 digits", d.IMEI)
		}
		r.Add(d)
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("registry: %s contains no devices", path)
	}
	return r, nil
}

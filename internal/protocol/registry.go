package protocol

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
)

// Device is a tracker we are willing to accept data from. Anything not in the registry
// is refused at login: an unknown IMEI is either a typo or an impersonation attempt.
type Device struct {
	IMEI  string `json:"imei"`
	Plate string `json:"plate"`
	Model string `json:"model"`
	Owner string `json:"owner"`
}

type Registry struct {
	mu      sync.RWMutex
	devices map[string]Device
}

func NewRegistry() *Registry {
	return &Registry{devices: map[string]Device{}}
}

func (r *Registry) Add(d Device) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.devices[d.IMEI] = d
}

func (r *Registry) Get(imei string) (Device, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.devices[imei]
	return d, ok
}

func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.devices)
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
	if r.Len() == 0 {
		return nil, fmt.Errorf("registry: %s contains no devices", path)
	}
	return r, nil
}

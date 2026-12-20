// Package store persists what the listener accepts.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/karim/tracker/internal/protocol"
)

// ErrPurgeUnsupported is returned by a store that cannot delete rows. The append-only file
// store is one: rewriting it would defeat the reason it exists.
var ErrPurgeUnsupported = errors.New("store: this store cannot delete rows")

// Event is anything that is not a position: logins, rejects, alerts.
type Event struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Device string    `json:"device"`
	Detail string    `json:"detail"`
}

// Store is the only interface the listener knows. Swapping the file store for Postgres
// is a constructor change, nothing else.
type Store interface {
	SavePosition(ctx context.Context, p protocol.Position, device protocol.Device) error
	SaveEvent(ctx context.Context, e Event) error
	Counts() (positions int64, events int64)
	Recent(limit int) []protocol.Position
	// Range reads one device's positions between two instants, oldest first. It exists for the
	// reports screen, which needs a period rather than "the newest N rows".
	Range(ctx context.Context, deviceRef string, from, to time.Time, limit int) ([]protocol.Position, error)
	// LastSeen reports when each device last delivered a position. The offline rule is
	// "no report within the window", so this is the only fact it needs.
	LastSeen() map[string]time.Time
	// PurgeDemoPositions deletes synthetic rows for the given IMEIs whose protocol label is
	// not keepProtocol. It exists so that changing the demo route cannot leave a trail from
	// the old route drawn on top of the new one, while rows from the current label survive a
	// restart. Only the IMEIs passed in are ever touched.
	PurgeDemoPositions(ctx context.Context, imeis []string, keepProtocol string) (int64, error)
	Close() error
}

type fileStore struct {
	mu        sync.Mutex
	posFile   *os.File
	evFile    *os.File
	positions int64
	events    int64
	ring      []protocol.Position
	ringSize  int
	lastSeen  map[string]time.Time
}

// OpenFile opens an append-only store. Each line is one JSON record, so a crash loses
// at most the line being written and the file stays readable with ordinary tools.
func OpenFile(dir string, ringSize int) (Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	pf, err := os.OpenFile(dir+"/positions.jsonl", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	ef, err := os.OpenFile(dir+"/events.jsonl", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &fileStore{posFile: pf, evFile: ef, ringSize: ringSize, lastSeen: map[string]time.Time{}}, nil
}

func (s *fileStore) SavePosition(_ context.Context, p protocol.Position, d protocol.Device) error {
	rec := struct {
		protocol.Position
		Plate string `json:"plate"`
		At    string `json:"at"`
	}{Position: p, Plate: d.Plate, At: time.Now().UTC().Format(time.RFC3339Nano)}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.posFile.Write(append(line, '\n')); err != nil {
		return err
	}
	s.positions++
	s.lastSeen[p.DeviceID] = time.Unix(p.Timestamp, 0).UTC()
	s.ring = append(s.ring, p)
	if len(s.ring) > s.ringSize {
		s.ring = s.ring[len(s.ring)-s.ringSize:]
	}
	return nil
}

func (s *fileStore) SaveEvent(_ context.Context, e Event) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.evFile.Write(append(line, '\n')); err != nil {
		return err
	}
	s.events++
	return nil
}

func (s *fileStore) Counts() (int64, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.positions, s.events
}

// Range reads the ring buffer for one device inside a period. The file store keeps only a
// ring, so a long period on a file-backed instance returns what the ring holds and the report
// says how many points it saw.
func (s *fileStore) Range(_ context.Context, deviceRef string, from, to time.Time, limit int) ([]protocol.Position, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.Position, 0, limit)
	for _, p := range s.ring {
		at := time.Unix(p.Timestamp, 0).UTC()
		if p.DeviceID != deviceRef || at.Before(from) || !at.Before(to) {
			continue
		}
		out = append(out, p)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *fileStore) Recent(limit int) []protocol.Position {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]protocol.Position(nil), s.ring...)
	// Newest by the device's clock, so a backlog arriving in one burst still reads in the
	// order it was driven.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Timestamp > out[j].Timestamp })
	if limit > len(out) {
		limit = len(out)
	}
	return out[:limit]
}

func (s *fileStore) LastSeen() map[string]time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]time.Time, len(s.lastSeen))
	for k, v := range s.lastSeen {
		out[k] = v
	}
	return out
}

// PurgeDemoPositions is not possible on an append-only file: removing a line would mean
// rewriting the file, which is the one thing this store promises not to do.
func (s *fileStore) PurgeDemoPositions(_ context.Context, _ []string, _ string) (int64, error) {
	return 0, ErrPurgeUnsupported
}

func (s *fileStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err1 := s.posFile.Close()
	err2 := s.evFile.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

// Memory is used by tests: same contract, no disk.
type Memory struct {
	mu        sync.Mutex
	Positions []protocol.Position
	Events    []Event
	seen      map[string]time.Time
}

func (m *Memory) SavePosition(_ context.Context, p protocol.Position, _ protocol.Device) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Positions = append(m.Positions, p)
	if m.seen == nil {
		m.seen = map[string]time.Time{}
	}
	m.seen[p.DeviceID] = time.Unix(p.Timestamp, 0).UTC()
	return nil
}

func (m *Memory) SaveEvent(_ context.Context, e Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Events = append(m.Events, e)
	return nil
}

func (m *Memory) Counts() (int64, int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(len(m.Positions)), int64(len(m.Events))
}

func (m *Memory) Recent(limit int) []protocol.Position {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]protocol.Position(nil), m.Positions...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Timestamp > out[j].Timestamp })
	if limit > len(out) {
		limit = len(out)
	}
	return out[:limit]
}

// Range reads one device's positions inside a period, oldest first.
func (m *Memory) Range(_ context.Context, deviceRef string, from, to time.Time, limit int) ([]protocol.Position, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]protocol.Position, 0, limit)
	for _, p := range m.Positions {
		at := time.Unix(p.Timestamp, 0).UTC()
		if p.DeviceID != deviceRef || at.Before(from) || !at.Before(to) {
			continue
		}
		out = append(out, p)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *Memory) LastSeen() map[string]time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]time.Time, len(m.seen))
	for k, v := range m.seen {
		out[k] = v
	}
	return out
}

func (m *Memory) PurgeDemoPositions(_ context.Context, imeis []string, keepProtocol string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	drop := make(map[string]bool, len(imeis))
	for _, imei := range imeis {
		drop[imei] = true
	}
	kept := m.Positions[:0]
	var removed int64
	for _, p := range m.Positions {
		if drop[p.DeviceID] && p.Protocol != keepProtocol {
			removed++
			continue
		}
		kept = append(kept, p)
	}
	m.Positions = kept
	for imei := range drop {
		var newest time.Time
		for _, p := range m.Positions {
			if p.DeviceID != imei {
				continue
			}
			if at := time.Unix(p.Timestamp, 0).UTC(); at.After(newest) {
				newest = at
			}
		}
		if newest.IsZero() {
			delete(m.seen, imei)
		} else {
			m.seen[imei] = newest
		}
	}
	return removed, nil
}

func (m *Memory) Close() error { return nil }

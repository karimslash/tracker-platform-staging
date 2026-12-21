package alert

import (
	"context"
	"errors"
	"sync"

	"github.com/karim/tracker/internal/geo"
)

// ErrNotReady is returned before the database is connected. It is a separate error from a
// storage failure on purpose: the screen says "not yet" for one and "broken" for the other.
var ErrNotReady = errors.New("alert: storage is not connected yet")

// Lazy is a Store that starts empty and is filled once the database connects.
//
// It exists because the HTTP server is built before the connection goroutine runs: a plain
// field assigned inside that goroutine would still be nil in the server that was already
// constructed, and every zones request would answer "not ready" forever while the database was
// in fact ready. This is the same shape the position store and the account store use.
type Lazy struct {
	mu sync.RWMutex
	s  Store
}

// NewLazy returns an empty holder.
func NewLazy() *Lazy { return &Lazy{} }

// Set installs the real store. Called once, from the bootstrap goroutine.
func (l *Lazy) Set(s Store) {
	l.mu.Lock()
	l.s = s
	l.mu.Unlock()
}

// Ready reports whether a store is installed.
func (l *Lazy) Ready() bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.s != nil
}

func (l *Lazy) get() (Store, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.s == nil {
		return nil, ErrNotReady
	}
	return l.s, nil
}

func (l *Lazy) Zones(ctx context.Context, company string) ([]geo.Zone, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	return s.Zones(ctx, company)
}

func (l *Lazy) CreateZone(ctx context.Context, company, createdBy string, z geo.Zone) error {
	s, err := l.get()
	if err != nil {
		return err
	}
	return s.CreateZone(ctx, company, createdBy, z)
}

func (l *Lazy) DeleteZone(ctx context.Context, company, id string) error {
	s, err := l.get()
	if err != nil {
		return err
	}
	return s.DeleteZone(ctx, company, id)
}

func (l *Lazy) SaveAlert(ctx context.Context, a Alert) error {
	s, err := l.get()
	if err != nil {
		return err
	}
	return s.SaveAlert(ctx, a)
}

func (l *Lazy) Alerts(ctx context.Context, company string, limit int) ([]Alert, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	return s.Alerts(ctx, company, limit)
}

func (l *Lazy) MarkSeen(ctx context.Context, company string, id int64, devices []string) (bool, error) {
	s, err := l.get()
	if err != nil {
		return false, err
	}
	return s.MarkSeen(ctx, company, id, devices)
}

func (l *Lazy) MarkAllSeen(ctx context.Context, company string, devices []string) (int64, error) {
	s, err := l.get()
	if err != nil {
		return 0, err
	}
	return s.MarkAllSeen(ctx, company, devices)
}

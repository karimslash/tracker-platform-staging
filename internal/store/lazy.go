package store

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/karim/tracker/internal/protocol"
)

// ErrNotReady is returned while the database is still being reached. The HTTP layer turns
// it into 503 rather than 500: the service is up, its storage is not, and that is a
// temporary state, not a bug.
var ErrNotReady = errors.New("store: not ready")

// Lazy is a Store that starts empty and receives the real store once the database is
// reachable. It exists because a container that exits when its database is slow to wake
// becomes a crash loop: on a free host the database and the app wake at the same moment,
// and whichever loses the race used to take the whole service down.
type Lazy struct {
	mu    sync.RWMutex
	inner Store
	at    time.Time
}

func NewLazy() *Lazy { return &Lazy{} }

// Set installs the real store. Safe to call once, from the connection goroutine.
func (l *Lazy) Set(s Store) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inner = s
	l.at = time.Now().UTC()
}

// Ready reports whether the real store is in place, and since when.
func (l *Lazy) Ready() (bool, time.Time) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.inner != nil, l.at
}

func (l *Lazy) get() (Store, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.inner == nil {
		return nil, ErrNotReady
	}
	return l.inner, nil
}

func (l *Lazy) SavePosition(ctx context.Context, p protocol.Position, d protocol.Device) error {
	s, err := l.get()
	if err != nil {
		return err
	}
	return s.SavePosition(ctx, p, d)
}

func (l *Lazy) SaveEvent(ctx context.Context, e Event) error {
	s, err := l.get()
	if err != nil {
		return err
	}
	return s.SaveEvent(ctx, e)
}

func (l *Lazy) Counts() (int64, int64) {
	s, err := l.get()
	if err != nil {
		return 0, 0
	}
	return s.Counts()
}

func (l *Lazy) Recent(limit int) []protocol.Position {
	s, err := l.get()
	if err != nil {
		return nil
	}
	return s.Recent(limit)
}

func (l *Lazy) LastSeen() map[string]time.Time {
	s, err := l.get()
	if err != nil {
		return nil
	}
	return s.LastSeen()
}

func (l *Lazy) PurgeDemoPositions(ctx context.Context, imeis []string, keepProtocol string) (int64, error) {
	s, err := l.get()
	if err != nil {
		return 0, err
	}
	return s.PurgeDemoPositions(ctx, imeis, keepProtocol)
}

func (l *Lazy) Close() error {
	s, err := l.get()
	if err != nil {
		return nil
	}
	return s.Close()
}

// Range delegates to the attached store.
func (l *Lazy) Range(ctx context.Context, deviceRef string, from, to time.Time, limit int) ([]protocol.Position, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	return s.Range(ctx, deviceRef, from, to, limit)
}

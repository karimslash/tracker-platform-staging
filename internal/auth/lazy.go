package auth

import (
	"errors"
	"sync"
	"time"
)

// ErrNotReady means the database that holds people and sessions has not answered yet. It is
// its own error because the alternative - answering "wrong password" while the database is
// asleep - tells a person something false about their own account.
var ErrNotReady = errors.New("auth: the account store is not ready")

// Lazy is a Store that starts empty and is filled in once the database answers. The process
// opens its port before the database is up (a container that waits is reported as down), so
// something has to be able to say "not yet" without pretending the answer is "no".
type Lazy struct {
	mu    sync.RWMutex
	inner Store
}

// NewLazy builds an empty handle.
func NewLazy() *Lazy { return &Lazy{} }

// Set attaches the real store.
func (l *Lazy) Set(s Store) {
	l.mu.Lock()
	l.inner = s
	l.mu.Unlock()
}

// Ready reports whether the store is attached, so the health page can say so.
func (l *Lazy) Ready() bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.inner != nil
}

func (l *Lazy) get() (Store, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.inner == nil {
		return nil, ErrNotReady
	}
	return l.inner, nil
}

func (l *Lazy) UserByUsername(username string) (*User, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	return s.UserByUsername(username)
}

func (l *Lazy) UserByID(id string) (*User, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	return s.UserByID(id)
}

func (l *Lazy) CreateSession(userID string, ttl time.Duration) (Session, error) {
	s, err := l.get()
	if err != nil {
		return Session{}, err
	}
	return s.CreateSession(userID, ttl)
}

func (l *Lazy) SessionUser(token string) (*User, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	return s.SessionUser(token)
}

func (l *Lazy) DeleteSession(token string) error {
	s, err := l.get()
	if err != nil {
		return err
	}
	return s.DeleteSession(token)
}

// Admin exposes the administration surface when the attached store has one. It returns false
// rather than a nil interface so a caller cannot call a method on nothing.
func (l *Lazy) Admin() (Admin, bool) {
	s, err := l.get()
	if err != nil {
		return nil, false
	}
	a, ok := s.(Admin)
	return a, ok
}

// Billing exposes the plans and invoices surface when the attached store has one.
func (l *Lazy) Billing() (Billing, bool) {
	s, err := l.get()
	if err != nil {
		return nil, false
	}
	b, ok := s.(Billing)
	return b, ok
}

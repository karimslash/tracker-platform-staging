package auth

import (
	"context"
	"errors"
	"sort"
)

// MemoryAdmin is the in-memory Admin used by tests. It is a real implementation of the same
// rules, not a stub: a handler test that passes against this passes against the database as
// long as the queries are right, which is what the integration test is for.

// Companies lists the tenants in memory, alphabetically.
func (m *Memory) ListCompanies(ctx context.Context) ([]Company, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Company, 0, len(m.companies))
	for id, name := range m.companies {
		c := Company{ID: id, Name: name}
		for _, u := range m.users {
			if u.Company == id {
				c.Users++
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// CreateCompany adds a tenant, refusing a duplicate id.
func (m *Memory) CreateCompany(ctx context.Context, id, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.companies[id]; ok {
		return ErrExists
	}
	m.companies[id] = name
	return nil
}

// ListUsers returns everyone, sorted by username.
func (m *Memory) ListUsers(ctx context.Context) ([]User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]User, 0, len(m.byID))
	for _, u := range m.byID {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

// CreateUser adds a person with a fresh verifier.
func (m *Memory) CreateUser(ctx context.Context, u *User, password string) error {
	if len(password) < 10 {
		return ErrPasswordTooShort
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[NormalizeUsername(u.Username)]; ok {
		return ErrExists
	}
	salt, err := randomHex(16)
	if err != nil {
		return err
	}
	hash, err := HashPassword(password, salt, DefaultIterations)
	if err != nil {
		return err
	}
	u.Username = NormalizeUsername(u.Username)
	u.Salt, u.Hash, u.Iterations = salt, hash, DefaultIterations
	cp := *u
	m.users[u.Username] = &cp
	m.byID[u.ID] = &cp
	return nil
}

// UpdateUser changes the editable fields of a person.
func (m *Memory) UpdateUser(ctx context.Context, u *User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.byID[u.ID]
	if !ok {
		return ErrNotFound
	}
	cur.Name = u.Name
	cur.Role = u.Role
	cur.Company = u.Company
	cur.Group = u.Group
	return nil
}

// SetPassword replaces the verifier for a person.
func (m *Memory) SetPassword(ctx context.Context, userID, password string) error {
	if len(password) < 10 {
		return ErrPasswordTooShort
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.byID[userID]
	if !ok {
		return ErrNotFound
	}
	salt, err := randomHex(16)
	if err != nil {
		return err
	}
	hash, err := HashPassword(password, salt, DefaultIterations)
	if err != nil {
		return err
	}
	cur.Salt, cur.Hash, cur.Iterations = salt, hash, DefaultIterations
	return nil
}

// SetDisabled stops a person signing in without removing them.
func (m *Memory) SetDisabled(ctx context.Context, userID string, disabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.byID[userID]
	if !ok {
		return ErrNotFound
	}
	cur.Disabled = disabled
	return nil
}

// SetDevices replaces the assignment list.
func (m *Memory) SetDevices(ctx context.Context, userID string, refs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.byID[userID]
	if !ok {
		return ErrNotFound
	}
	cur.Devices = append([]string(nil), refs...)
	return nil
}

// UserByUsername must refuse a disabled account with the same answer as a wrong password.
func (m *Memory) checkDisabled(u *User) (*User, error) {
	if u != nil && u.Disabled {
		return nil, ErrInvalidCredentials
	}
	return u, nil
}

var _ Admin = (*Memory)(nil)

// ErrPasswordTooShort is the one password rule the product states out loud.
var ErrPasswordTooShort = errors.New("auth: a password must be at least 10 characters")

// DeleteUser removes a person from memory, with their sessions.
func (m *Memory) DeleteUser(ctx context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[userID]
	if !ok {
		return ErrNotFound
	}
	delete(m.byID, userID)
	delete(m.users, NormalizeUsername(u.Username))
	for token, s := range m.sessions {
		if s.UserID == userID {
			delete(m.sessions, token)
		}
	}
	return nil
}

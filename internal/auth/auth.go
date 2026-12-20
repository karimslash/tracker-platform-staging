// Package auth is the identity and permission layer: who a person is, which company and
// group they belong to, and what they are allowed to do. The roles are the ones a real
// tracking operation uses, not one screen per job title: the point is that a client sees
// their own vehicle and nothing else, and a dispatcher cannot add users.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"crypto/pbkdf2"
)

// Role is a person's job in the operation.
type Role string

const (
	RoleAdmin      Role = "admin"      // runs the platform across companies
	RoleManager    Role = "manager"    // runs one company: people, devices, everything in it
	RoleSupervisor Role = "supervisor" // watches a group, may act on its devices
	RoleDispatcher Role = "dispatcher" // moves vehicles: live positions and commands, no admin
	RoleClient     Role = "client"     // owns vehicles: sees only what was assigned to them
	RoleViewer     Role = "viewer"     // read-only oversight, no commands
)

// Capability is a single thing someone may do. Permissions are checked as capabilities, not
// as role names scattered through handlers, so the matrix lives in one place and can be
// tested row by row.
type Capability string

const (
	CapPositions Capability = "positions.view"
	CapTrips     Capability = "trips.view"
	CapCommands  Capability = "commands.send"
	CapUsers     Capability = "users.manage"
	CapDevices   Capability = "devices.manage"
	CapTenants   Capability = "tenants.manage"
)

var allRoles = []Role{RoleAdmin, RoleManager, RoleSupervisor, RoleDispatcher, RoleClient, RoleViewer}

// AllRoles lists every role, for tests and for the panel.
func AllRoles() []Role { return append([]Role(nil), allRoles...) }

// roleCapabilities is the whole permission model. Read it as a table: each role either has a
// capability or it does not. Everything else in the product asks this table, so a change here
// is a change of policy and shows up in the tests immediately.
var roleCapabilities = map[Role]map[Capability]bool{
	RoleAdmin:      {CapPositions: true, CapTrips: true, CapCommands: true, CapUsers: true, CapDevices: true, CapTenants: true},
	RoleManager:    {CapPositions: true, CapTrips: true, CapCommands: true, CapUsers: true, CapDevices: true},
	RoleSupervisor: {CapPositions: true, CapTrips: true, CapCommands: true},
	RoleDispatcher: {CapPositions: true, CapTrips: true, CapCommands: true},
	RoleClient:     {CapPositions: true, CapTrips: true},
	RoleViewer:     {CapPositions: true, CapTrips: true},
}

// ValidRole reports whether a string is a role we know.
func ValidRole(r string) bool {
	_, ok := roleCapabilities[Role(r)]
	return ok
}

// User is one person. Company and Group decide what they can see; Devices is the explicit
// assignment list a client or viewer lives on.
type User struct {
	ID       string
	Username string
	Name     string
	Role     Role
	Company  string
	Group    string
	Devices  []string

	Salt       string
	Hash       string
	Iterations int
	// Disabled is a person who may no longer sign in but whose history stays. It is not the
	// same as deleting them: a disabled driver still owns the trips they drove.
	Disabled bool
}

// Can reports whether the user holds a capability.
func (u *User) Can(c Capability) bool {
	if u == nil {
		return false
	}
	return roleCapabilities[u.Role][c]
}

// Capabilities lists what the user may do, for the panel to render.
func (u *User) Capabilities() []Capability {
	if u == nil {
		return nil
	}
	out := make([]Capability, 0, len(roleCapabilities[u.Role]))
	for _, c := range []Capability{CapPositions, CapTrips, CapCommands, CapUsers, CapDevices, CapTenants} {
		if roleCapabilities[u.Role][c] {
			out = append(out, c)
		}
	}
	return out
}

// DeviceScope is the slice of the fleet a device belongs to.
type DeviceScope struct {
	Company string
	Group   string
}

// Allows reports whether this user may see or act on one device. The rule is deliberately
// narrow: a client and a viewer only ever see what was assigned to them, by name.
func (u *User) Allows(d DeviceScope, deviceID string) bool {
	if u == nil {
		return false
	}
	switch u.Role {
	case RoleAdmin:
		return true
	case RoleManager:
		return u.Company != "" && d.Company == u.Company
	case RoleSupervisor, RoleDispatcher:
		if u.Company == "" || d.Company != u.Company {
			return false
		}
		return u.Group == "" || d.Group == u.Group
	case RoleClient, RoleViewer:
		for _, id := range u.Devices {
			if id == deviceID {
				return true
			}
		}
		return false
	}
	return false
}

// Errors the store and the handlers share.
var (
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrNoSession          = errors.New("auth: no session")
	ErrSessionExpired     = errors.New("auth: session expired")
)

// HashPassword derives a verifier from a password with a per-user salt. PBKDF2 is in the
// standard library and is enough here; the salt and iteration count travel with the user so
// the cost can be raised later without locking anyone out.
func HashPassword(password, salt string, iterations int) (string, error) {
	if iterations <= 0 {
		iterations = DefaultIterations
	}
	if salt == "" {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		salt = hex.EncodeToString(buf)
	}
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), iterations, 32)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(key), nil
}

// DefaultIterations is the PBKDF2 cost. High enough to be slow for a guesser, low enough that
// a login on a free instance stays quick.
const DefaultIterations = 120000

// CheckPassword verifies a password against the stored salt and hash in constant time.
func CheckPassword(u *User, password string) bool {
	if u == nil || u.Hash == "" {
		return false
	}
	got, err := HashPassword(password, u.Salt, u.Iterations)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(u.Hash)) == 1
}

// Session is a logged-in browser or script. The token is opaque and random: it carries no
// claims, so revoking it is deleting one row.
type Session struct {
	Token   string
	UserID  string
	Expires time.Time
}

// Store is where users and sessions live. In memory for staging; the interface is what a
// database implementation has to satisfy.
type Store interface {
	UserByUsername(username string) (*User, error)
	UserByID(id string) (*User, error)
	CreateSession(userID string, ttl time.Duration) (Session, error)
	SessionUser(token string) (*User, error)
	DeleteSession(token string) error
}

// Memory is an in-memory Store. Sessions do not survive a restart, which is honest for a
// staging service: a restart logs everyone out.
type Memory struct {
	mu        sync.Mutex
	users     map[string]*User // by lower-case username
	byID      map[string]*User
	sessions  map[string]Session
	companies map[string]string
	plans     map[string]Plan
	subs      map[string]Subscription
	invoices  []Invoice
	now       func() time.Time
	// DeviceCount lets a test tell the memory store how many devices a company has, without
	// teaching it about the device registry it deliberately knows nothing about.
	DeviceCount func(companyID string) int
}

// NewMemory builds a store from a list of users.
func NewMemory(users []*User) *Memory {
	m := &Memory{users: map[string]*User{}, byID: map[string]*User{},
		sessions: map[string]Session{}, companies: map[string]string{}}
	for _, u := range users {
		m.users[strings.ToLower(u.Username)] = u
		m.byID[u.ID] = u
		if u.Company != "" {
			m.companies[u.Company] = u.Company
		}
	}
	return m
}

func (m *Memory) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// SetClock lets tests move time without sleeping.
func (m *Memory) SetClock(f func() time.Time) { m.now = f }

func (m *Memory) UserByUsername(username string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[strings.ToLower(strings.TrimSpace(username))]
	if !ok || u.Disabled {
		return nil, ErrInvalidCredentials
	}
	return u, nil
}

func (m *Memory) UserByID(id string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[id]
	if !ok {
		return nil, ErrInvalidCredentials
	}
	return u, nil
}

func (m *Memory) CreateSession(userID string, ttl time.Duration) (Session, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return Session{}, err
	}
	s := Session{Token: hex.EncodeToString(buf), UserID: userID, Expires: m.clock().Add(ttl)}
	m.mu.Lock()
	m.sessions[s.Token] = s
	m.mu.Unlock()
	return s, nil
}

func (m *Memory) SessionUser(token string) (*User, error) {
	if token == "" {
		return nil, ErrNoSession
	}
	m.mu.Lock()
	s, ok := m.sessions[token]
	if ok && !m.clock().Before(s.Expires) {
		delete(m.sessions, token)
		ok = false
	}
	m.mu.Unlock()
	if !ok {
		return nil, ErrSessionExpired
	}
	u, err := m.UserByID(s.UserID)
	if err != nil {
		return nil, err
	}
	if u.Disabled {
		return nil, ErrInvalidCredentials
	}
	return u, nil
}

func (m *Memory) DeleteSession(token string) error {
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
	return nil
}

//go:embed users.json
var seedJSON []byte

// SeedUsers reads the staging accounts. The file holds PBKDF2 verifiers, never passwords:
// the plaintext exists only in the message that handed the accounts over.
func SeedUsers() ([]*User, error) {
	var users []*User
	if err := json.Unmarshal(seedJSON, &users); err != nil {
		return nil, err
	}
	return users, nil
}

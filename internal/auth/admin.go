package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
)

// Admin is the part of the account store that the administration screen uses. It is separate
// from Store because reading a session and creating a person are different jobs: a handler that
// can do the first has no business doing the second by accident.
//
// Every method that changes something is written so the caller cannot be tricked into widening
// a scope: the handler decides which company the actor may touch, and these methods only do
// what they are told.
type Admin interface {
	Store
	ListCompanies(ctx context.Context) ([]Company, error)
	CreateCompany(ctx context.Context, id, name string) error
	ListUsers(ctx context.Context) ([]User, error)
	CreateUser(ctx context.Context, u *User, password string) error
	UpdateUser(ctx context.Context, u *User) error
	SetPassword(ctx context.Context, userID, password string) error
	SetDisabled(ctx context.Context, userID string, disabled bool) error
	SetDevices(ctx context.Context, userID string, refs []string) error
	// DeleteUser removes a person entirely. It exists for a mistake - a test account, a
	// duplicate, a typo - not for a person who left: that is what disabling is for, because
	// the trips they drove are still theirs.
	DeleteUser(ctx context.Context, userID string) error
}

// Company is a tenant: the unit permissions are scoped to.
type Company struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Users int    `json:"users"`
}

// ErrNotFound is returned when the thing being changed does not exist.
var ErrNotFound = errors.New("auth: not found")

// ErrExists is returned when a username is taken.
var ErrExists = errors.New("auth: already exists")

// NewUser builds a person with a fresh id, salt and password hash. The plaintext is not kept
// anywhere: the caller shows it once and forgets it.
func NewUser(username, name string, role Role, company, group, password string) (*User, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	if username == "" {
		return nil, errors.New("auth: a username is required")
	}
	if len(password) < 10 {
		return nil, errors.New("auth: a password must be at least 10 characters")
	}
	idb := make([]byte, 8)
	if _, err := rand.Read(idb); err != nil {
		return nil, err
	}
	saltb := make([]byte, 16)
	if _, err := rand.Read(saltb); err != nil {
		return nil, err
	}
	salt := hex.EncodeToString(saltb)
	hash, err := HashPassword(password, salt, DefaultIterations)
	if err != nil {
		return nil, err
	}
	return &User{ID: "u-" + hex.EncodeToString(idb), Username: username, Name: name,
		Role: role, Company: company, Group: group, Salt: salt, Hash: hash,
		Iterations: DefaultIterations}, nil
}

// GeneratePassword makes a readable password: no letters that look alike in Arabic or Latin
// script, and long enough that nobody has to be told to make it longer.
func GeneratePassword() (string, error) {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	word := make([]byte, 0, 8)
	for _, b := range buf {
		word = append(word, alphabet[int(b)%len(alphabet)])
	}
	buf2 := make([]byte, 4)
	if _, err := rand.Read(buf2); err != nil {
		return "", err
	}
	digits := make([]byte, 0, 4)
	for _, b := range buf2 {
		digits = append(digits, '0'+b%10)
	}
	return string(word) + "-" + string(digits) + "-lab", nil
}

// ValidRoleName reports whether a role string is one the product knows, so a form cannot invent
// a role that the permission table would silently treat as powerless.
func ValidRoleName(s string) bool { return ValidRole(s) }

// CanManageCompany reports whether the actor may change accounts in the target company. Admin
// runs the platform, so it may touch any company; a manager only its own.
func CanManageCompany(actor *User, company string) bool {
	if actor == nil {
		return false
	}
	if !actor.Can(CapUsers) {
		return false
	}
	if actor.Role == RoleAdmin {
		return true
	}
	return actor.Company != "" && actor.Company == company
}

// CanGrantRole reports whether the actor may hand out a role. Only an admin may create another
// admin: otherwise a manager could promote itself out of its own company.
func CanGrantRole(actor *User, role Role) bool {
	if actor == nil {
		return false
	}
	if !actor.Can(CapUsers) {
		return false
	}
	if role == RoleAdmin {
		return actor.Role == RoleAdmin
	}
	return ValidRole(string(role))
}

// NormalizeUsername is the stored form: trimmed and lower-case, so "Ahmed" and "ahmed" are one
// person and nobody is confused by a login that worked yesterday.
func NormalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ErrForbidden is returned when the actor may not do the thing it asked for.
var ErrForbidden = errors.New("auth: forbidden")

// randomHex is the one place that makes salts and ids, so nobody reaches for math/rand.
func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

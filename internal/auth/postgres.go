package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PG is the database-backed Store: people and sessions live in rows, so a restart does not
// sign the whole company out and revoking a session is deleting one row.
//
// Two rules are built in rather than left to callers. Only the hash of a session token is
// stored, so a copy of the database cannot be replayed as a login. And a disabled account is
// refused with the same error as a wrong password, so the answer does not tell an attacker
// which usernames exist.
type PG struct {
	db  *sql.DB
	now func() time.Time
}

// OpenPostgresStore wraps a connected database handle.
func OpenPostgresStore(db *sql.DB) *PG {
	return &PG{db: db}
}

// SetClock lets tests move time without sleeping.
func (p *PG) SetClock(f func() time.Time) { p.now = f }

func (p *PG) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// HashToken is the stored form of a session token. The token itself never reaches the database.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (p *PG) load(ctx context.Context, where string, arg any, allowDisabled bool) (*User, error) {
	var u User
	var role string
	var disabled bool
	q := `SELECT id, username, name, role, COALESCE(company_id, ''), group_name, disabled,
	             salt, hash, iterations FROM users WHERE ` + where
	err := p.db.QueryRowContext(ctx, q, arg).Scan(&u.ID, &u.Username, &u.Name, &role,
		&u.Company, &u.Group, &disabled, &u.Salt, &u.Hash, &u.Iterations)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load user: %w", err)
	}
	if disabled && !allowDisabled {
		// The same refusal as a wrong password: whether an account exists is not something
		// an unauthenticated caller gets to learn.
		return nil, ErrInvalidCredentials
	}
	u.Role = Role(role)
	u.Disabled = disabled
	devices, err := p.devices(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	u.Devices = devices
	return &u, nil
}

func (p *PG) devices(ctx context.Context, userID string) ([]string, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT device_ref FROM user_devices WHERE user_id = $1 ORDER BY device_ref`, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: load assignments: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, fmt.Errorf("auth: %w", err)
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}

// UserByUsername finds a person by the name they type. The comparison is case-insensitive
// because a person who typed their name with a capital letter has not made a mistake.
func (p *PG) UserByUsername(username string) (*User, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return p.load(ctx, `lower(username) = lower($1)`, strings.TrimSpace(username), false)
}

// UserByID finds a person by their stable id.
func (p *PG) UserByID(id string) (*User, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// By id the caller is already trusted (a session, or an admin screen that has to show and
	// change a disabled account). Refusing here would make a disabled person impossible to
	// re-enable or delete.
	return p.load(ctx, `id = $1`, id, true)
}

// CreateSession mints a token, stores only its hash, and returns the token to the caller.
func (p *PG) CreateSession(userID string, ttl time.Duration) (Session, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return Session{}, err
	}
	s := Session{Token: hex.EncodeToString(buf), UserID: userID, Expires: p.clock().Add(ttl)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Expired rows are cleared here rather than by a cron: one delete per login is cheap and
	// it keeps the table from growing forever on a host with no scheduler.
	if _, err := p.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= now()`); err != nil {
		return Session{}, fmt.Errorf("auth: purge sessions: %w", err)
	}
	if _, err := p.db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		HashToken(s.Token), userID, s.Expires); err != nil {
		return Session{}, fmt.Errorf("auth: create session: %w", err)
	}
	return s, nil
}

// SessionUser resolves a token to its person, refusing an expired one.
func (p *PG) SessionUser(token string) (*User, error) {
	if token == "" {
		return nil, ErrNoSession
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var userID string
	var expires time.Time
	err := p.db.QueryRowContext(ctx,
		`SELECT user_id, expires_at FROM sessions WHERE token_hash = $1`,
		HashToken(token)).Scan(&userID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSessionExpired
	}
	if err != nil {
		return nil, fmt.Errorf("auth: session: %w", err)
	}
	if !p.clock().Before(expires) {
		_ = p.DeleteSession(token)
		return nil, ErrSessionExpired
	}
	u, err := p.UserByID(userID)
	if err != nil {
		return nil, err
	}
	if u.Disabled {
		// A session that outlived the account's disabling must stop working now, not at the
		// next login.
		return nil, ErrInvalidCredentials
	}
	return u, nil
}

// DeleteSession signs one browser out.
func (p *PG) DeleteSession(token string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE token_hash = $1`, HashToken(token)); err != nil {
		return fmt.Errorf("auth: delete session: %w", err)
	}
	return nil
}

// TouchLogin records that someone signed in. It is a convenience for the operator, not part of
// the permission model, so a failure here must never fail the login.
func (p *PG) TouchLogin(userID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = p.db.ExecContext(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, userID)
}

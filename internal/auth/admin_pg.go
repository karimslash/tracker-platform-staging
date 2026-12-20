package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// The administration queries. They are plain SQL against the same tables the login path reads,
// so an account created here is an account that can sign in immediately - there is no second
// copy of the truth to fall out of step.

func adminCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// ListCompanies returns every company with how many people it holds.
func (p *PG) ListCompanies(ctx context.Context) ([]Company, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT c.id, c.name, count(u.id)
		  FROM companies c
		  LEFT JOIN users u ON u.company_id = c.id
		 GROUP BY c.id, c.name
		 ORDER BY c.id`)
	if err != nil {
		return nil, fmt.Errorf("auth: list companies: %w", err)
	}
	defer rows.Close()
	var out []Company
	for rows.Next() {
		var c Company
		if err := rows.Scan(&c.ID, &c.Name, &c.Users); err != nil {
			return nil, fmt.Errorf("auth: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CreateCompany adds a tenant. An id that already exists is refused rather than merged: two
// companies that silently became one is a data problem nobody would notice until a client sees
// another client's vehicles.
func (p *PG) CreateCompany(ctx context.Context, id, name string) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO companies (id, name) VALUES ($1, $2)`, id, name)
	if isUnique(err) {
		return ErrExists
	}
	if err != nil {
		return fmt.Errorf("auth: create company: %w", err)
	}
	return nil
}

// ListUsers returns everyone, with their assigned devices. It is the admin screen's only source,
// so it carries the fields that screen shows and nothing secret: no hash is returned here.
func (p *PG) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT u.id, u.username, u.name, u.role, COALESCE(u.company_id, ''), u.group_name, u.disabled,
		       COALESCE(array_agg(ud.device_ref ORDER BY ud.device_ref)
		                FILTER (WHERE ud.device_ref IS NOT NULL), '{}')
		  FROM users u
		  LEFT JOIN user_devices ud ON ud.user_id = u.id
		 GROUP BY u.id
		 ORDER BY u.username`)
	if err != nil {
		return nil, fmt.Errorf("auth: list users: %w", err)
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var role string
		var disabled bool
		if err := rows.Scan(&u.ID, &u.Username, &u.Name, &role, &u.Company, &u.Group,
			&disabled, pq.Array(&u.Devices)); err != nil {
			return nil, fmt.Errorf("auth: list users: %w", err)
		}
		u.Role = Role(role)
		if disabled {
			u.Disabled = true
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CreateUser writes a person and their device assignments in one transaction.
func (p *PG) CreateUser(ctx context.Context, u *User, password string) error {
	salt, hash, err := newHash(password)
	if err != nil {
		return err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("auth: create user: %w", err)
	}
	defer tx.Rollback()
	var company any
	if u.Company != "" {
		company = u.Company
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO users (id, username, name, role, company_id, group_name, salt, hash, iterations)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		u.ID, NormalizeUsername(u.Username), u.Name, string(u.Role), company, u.Group,
		salt, hash, DefaultIterations)
	if isUnique(err) {
		return ErrExists
	}
	if err != nil {
		return fmt.Errorf("auth: create user: %w", err)
	}
	for _, ref := range u.Devices {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO user_devices (user_id, device_ref) VALUES ($1,$2) ON CONFLICT DO NOTHING`,
			u.ID, ref); err != nil {
			return fmt.Errorf("auth: assign: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("auth: create user: %w", err)
	}
	u.Salt, u.Hash, u.Iterations = salt, hash, DefaultIterations
	return nil
}

// UpdateUser changes the fields a screen may change. The username is deliberately not one of
// them: it is what a person types to sign in, and renaming it silently is how someone loses
// access to their own account.
func (p *PG) UpdateUser(ctx context.Context, u *User) error {
	var company any
	if u.Company != "" {
		company = u.Company
	}
	res, err := p.db.ExecContext(ctx, `
		UPDATE users SET name = $2, role = $3, company_id = $4, group_name = $5 WHERE id = $1`,
		u.ID, u.Name, string(u.Role), company, u.Group)
	if err != nil {
		return fmt.Errorf("auth: update user: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPassword replaces the verifier. It takes the plaintext, hashes it and stores nothing else;
// every existing session of that person is left alone deliberately - signing them out is a
// separate, explicit act, and doing it here would surprise an admin resetting a forgotten
// password for someone who is signed in on a phone.
func (p *PG) SetPassword(ctx context.Context, userID, password string) error {
	salt, hash, err := newHash(password)
	if err != nil {
		return err
	}
	res, err := p.db.ExecContext(ctx, `
		UPDATE users SET salt = $2, hash = $3, iterations = $4 WHERE id = $1`,
		userID, salt, hash, DefaultIterations)
	if err != nil {
		return fmt.Errorf("auth: set password: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetDisabled stops a person signing in without deleting their history.
func (p *PG) SetDisabled(ctx context.Context, userID string, disabled bool) error {
	res, err := p.db.ExecContext(ctx, `UPDATE users SET disabled = $2 WHERE id = $1`, userID, disabled)
	if err != nil {
		return fmt.Errorf("auth: disable user: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetDevices replaces the assignment list in one transaction, so a half-written list can never
// be read by a request that arrives mid-edit.
func (p *PG) SetDevices(ctx context.Context, userID string, refs []string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("auth: set devices: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_devices WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("auth: set devices: %w", err)
	}
	for _, ref := range refs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO user_devices (user_id, device_ref) VALUES ($1,$2) ON CONFLICT DO NOTHING`,
			userID, ref); err != nil {
			return fmt.Errorf("auth: set devices: %w", err)
		}
	}
	return tx.Commit()
}

func newHash(password string) (string, string, error) {
	if len(password) < 10 {
		return "", "", ErrPasswordTooShort
	}
	salt, err := randomHex(16)
	if err != nil {
		return "", "", err
	}
	hash, err := HashPassword(password, salt, DefaultIterations)
	if err != nil {
		return "", "", err
	}
	return salt, hash, nil
}

func isUnique(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}

var _ Admin = (*PG)(nil)
var _ = sql.ErrNoRows

// DeleteUser removes a person. Sessions and device assignments go with it: a deleted account
// that can still sign in, or still owns a vehicle, is the worst of both.
func (p *PG) DeleteUser(ctx context.Context, userID string) error {
	res, err := p.db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, userID)
	if err != nil {
		return fmt.Errorf("auth: delete user: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

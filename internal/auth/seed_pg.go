package auth

import (
	"context"
	"database/sql"
	"fmt"
)

// SeedUsersInto writes the staging accounts into an empty users table, once.
//
// It exists so the move from a file to a database does not lose the accounts that are already
// handed out: on the first boot after this change the table is empty, the file is imported, and
// from then on the database is the record. On every later boot the table is not empty and this
// does nothing - an import that runs twice would overwrite a password someone changed.
func SeedUsersInto(ctx context.Context, db *sql.DB, users []*User) (int, error) {
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("auth: seed: %w", err)
	}
	if count > 0 {
		return 0, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("auth: seed: %w", err)
	}
	defer tx.Rollback()

	companies := map[string]bool{}
	for _, u := range users {
		if u.Company != "" {
			companies[u.Company] = true
		}
	}
	for id := range companies {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO companies (id, name) VALUES ($1, $1) ON CONFLICT (id) DO NOTHING`, id); err != nil {
			return 0, fmt.Errorf("auth: seed company %s: %w", id, err)
		}
	}

	written := 0
	for _, u := range users {
		var company any
		if u.Company != "" {
			company = u.Company
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO users (id, username, name, role, company_id, group_name, salt, hash, iterations)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			u.ID, u.Username, u.Name, string(u.Role), company, u.Group,
			u.Salt, u.Hash, u.Iterations); err != nil {
			return 0, fmt.Errorf("auth: seed user %s: %w", u.Username, err)
		}
		for _, d := range u.Devices {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_devices (user_id, device_ref) VALUES ($1, $2)
				 ON CONFLICT DO NOTHING`, u.ID, d); err != nil {
				return 0, fmt.Errorf("auth: seed assignment %s/%s: %w", u.Username, d, err)
			}
		}
		written++
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("auth: seed: %w", err)
	}
	return written, nil
}

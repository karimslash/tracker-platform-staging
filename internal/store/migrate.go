package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"sort"
	"strings"
)

// Migrations are numbered files applied once, in order, each in its own transaction, with the
// number recorded in schema_migrations. The alternative - one growing schema.sql re-run on
// every boot - works until the first change that is not a CREATE IF NOT EXISTS, and then it
// either fails or, worse, silently leaves the database in a shape the code no longer expects.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

// migration is one numbered file, parsed out of the embedded set.
type migration struct {
	version string
	name    string
	sql     string
}

// migrations returns every embedded migration, sorted by version. Sorting by the number and
// not by the filename is deliberate: 10 must come after 9, which a string sort gets wrong the
// day there are ten of them.
func migrations() ([]migration, error) {
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return nil, fmt.Errorf("migrations: %w", err)
	}
	out := make([]migration, 0, len(entries))
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		raw, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("migrations: read %s: %w", e.Name(), err)
		}
		parts := strings.SplitN(e.Name(), "_", 2)
		if len(parts) != 2 || parts[0] == "" {
			return nil, fmt.Errorf("migrations: %s is not named <number>_<name>.sql", e.Name())
		}
		version := parts[0]
		for _, r := range version {
			if r < '0' || r > '9' {
				return nil, fmt.Errorf("migrations: %s does not start with a number", e.Name())
			}
		}
		if seen[version] {
			return nil, fmt.Errorf("migrations: two files share the version %s", version)
		}
		seen[version] = true
		out = append(out, migration{version: version, name: e.Name(), sql: string(raw)})
	}
	sort.Slice(out, func(i, j int) bool { return lessVersion(out[i].version, out[j].version) })
	return out, nil
}

// lessVersion compares two all-digit version strings numerically without parsing them into a
// width-limited integer.
func lessVersion(a, b string) bool {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// Migrate applies every migration that has not been applied yet. It is safe to call on every
// boot: an applied version is skipped, and the whole thing is a no-op once the database is
// current.
func Migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    text PRIMARY KEY,
		name       text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("migrations: cannot create the ledger: %w", err)
	}
	applied := map[string]bool{}
	rows, err := db.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("migrations: cannot read the ledger: %w", err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return fmt.Errorf("migrations: %w", err)
		}
		applied[v] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}

	all, err := migrations()
	if err != nil {
		return err
	}
	for _, m := range all {
		if applied[m.version] {
			continue
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("migrations: %s: %w", m.name, err)
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrations: %s: %w", m.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`, m.version, m.name); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrations: recording %s: %w", m.name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migrations: commit %s: %w", m.name, err)
		}
	}
	return nil
}

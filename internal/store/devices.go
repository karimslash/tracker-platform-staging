package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/karim/tracker/internal/protocol"
)

// Devices live in the database so that registering a vehicle is a row, not a deployment: the
// file that used to hold them could only be changed by whoever could change the code.
//
// The registry in memory is still how the request path reads them - a lookup per report should
// not be a round trip - so the database is the record and the registry is its copy, rebuilt at
// boot and after every change.

// LoadDevices reads every registered device.
func LoadDevices(ctx context.Context, db *sql.DB) ([]protocol.Device, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT imei, COALESCE(device_id, ''), plate, model, owner,
		       COALESCE(company_id, ''), group_name, demo
		  FROM devices ORDER BY imei`)
	if err != nil {
		return nil, fmt.Errorf("postgres: load devices: %w", err)
	}
	defer rows.Close()
	var out []protocol.Device
	for rows.Next() {
		var d protocol.Device
		if err := rows.Scan(&d.IMEI, &d.ID, &d.Plate, &d.Model, &d.Owner,
			&d.Company, &d.Group, &d.Demo); err != nil {
			return nil, fmt.Errorf("postgres: load devices: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SeedDevicesInto imports the staging registry into an empty devices table, once. On every
// later boot the table is not empty and nothing happens: an import that ran twice would undo a
// change made from the admin screen.
func SeedDevicesInto(ctx context.Context, db *sql.DB, devices []protocol.Device) (int, error) {
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM devices`).Scan(&count); err != nil {
		return 0, fmt.Errorf("postgres: seed devices: %w", err)
	}
	if count > 0 {
		return 0, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("postgres: seed devices: %w", err)
	}
	defer tx.Rollback()

	companies := map[string]bool{}
	for _, d := range devices {
		if d.Company != "" {
			companies[d.Company] = true
		}
	}
	for id := range companies {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO companies (id, name) VALUES ($1, $1) ON CONFLICT (id) DO NOTHING`, id); err != nil {
			return 0, fmt.Errorf("postgres: seed company %s: %w", id, err)
		}
	}
	written := 0
	for _, d := range devices {
		var deviceID, company any
		if d.ID != "" {
			deviceID = d.ID
		}
		if d.Company != "" {
			company = d.Company
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO devices (imei, device_id, plate, model, owner, company_id, group_name, demo)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (imei) DO NOTHING`,
			d.IMEI, deviceID, d.Plate, d.Model, d.Owner, company, d.Group, d.Demo); err != nil {
			return 0, fmt.Errorf("postgres: seed device %s: %w", d.IMEI, err)
		}
		written++
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("postgres: seed devices: %w", err)
	}
	return written, nil
}

package store

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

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

// UpdateDevice writes the fields the admin screen may change. The IMEI is the key and is not
// editable: it is the hardware identity a tracker reports under, and changing it would orphan
// every position already stored for that vehicle.
func (s *pgStore) UpdateDevice(ctx context.Context, d protocol.Device) error {
	var company any
	if d.Company != "" {
		company = d.Company
	}
	var deviceID any
	if d.ID != "" {
		deviceID = d.ID
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE devices
		   SET device_id = $2, plate = $3, model = $4, owner = $5,
		       company_id = $6, group_name = $7, demo = $8
		 WHERE imei = $1`,
		d.IMEI, deviceID, d.Plate, d.Model, d.Owner, company, d.Group, d.Demo)
	if err != nil {
		return fmt.Errorf("postgres: update device: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("postgres: update device: no device with that IMEI")
	}
	return nil
}

// Devices is the method form of LoadDevices, so a handler can hold an interface instead of a
// database handle.
func (s *pgStore) Devices(ctx context.Context) ([]protocol.Device, error) {
	return LoadDevices(ctx, s.db)
}

// DeviceRegistry is the writable device registry the administration screen needs. It is its own
// interface so a handler can hold it without holding a database handle.
type DeviceRegistry interface {
	Devices(ctx context.Context) ([]protocol.Device, error)
	UpdateDevice(ctx context.Context, d protocol.Device) error
}

// NewDeviceRegistry returns the device-registry part of a Postgres store.
func NewDeviceRegistry(db *sql.DB) DeviceRegistry { return &pgStore{db: db} }

var _ DeviceRegistry = (*pgStore)(nil)

// LazyRegistry is the device registry before the database answers, for the same reason the
// position store and the account store are lazy: the process opens its port first. Until the
// database is attached, a write says "not ready" instead of failing somewhere deeper.
type LazyRegistry struct {
	mu    sync.RWMutex
	inner DeviceRegistry
}

// NewLazyRegistry returns an empty handle.
func NewLazyRegistry() *LazyRegistry { return &LazyRegistry{} }

// Set attaches the real registry.
func (l *LazyRegistry) Set(r DeviceRegistry) {
	l.mu.Lock()
	l.inner = r
	l.mu.Unlock()
}

func (l *LazyRegistry) get() (DeviceRegistry, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.inner == nil {
		return nil, fmt.Errorf("store: the device registry is not ready")
	}
	return l.inner, nil
}

// Devices reads every registered device.
func (l *LazyRegistry) Devices(ctx context.Context) ([]protocol.Device, error) {
	r, err := l.get()
	if err != nil {
		return nil, err
	}
	return r.Devices(ctx)
}

// UpdateDevice writes one device.
func (l *LazyRegistry) UpdateDevice(ctx context.Context, d protocol.Device) error {
	r, err := l.get()
	if err != nil {
		return err
	}
	return r.UpdateDevice(ctx, d)
}

var _ DeviceRegistry = (*LazyRegistry)(nil)

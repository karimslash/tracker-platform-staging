package alert

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/karim/tracker/internal/geo"
)

// PG is the database-backed Store. Every query carries the company in its WHERE clause, so a
// bug in a handler cannot turn one tenant's zones into another's: the database refuses the row,
// it does not rely on the caller remembering to filter.
type PG struct{ db *sql.DB }

// OpenPG wraps a connected handle.
func OpenPG(db *sql.DB) *PG { return &PG{db: db} }

func (p *PG) Zones(ctx context.Context, company string) ([]geo.Zone, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, name, kind, lat, lon, radius_m, ring FROM zones WHERE company_id = $1 ORDER BY name`, company)
	if err != nil {
		return nil, fmt.Errorf("alert: zones: %w", err)
	}
	defer rows.Close()
	out := []geo.Zone{}
	for rows.Next() {
		var z geo.Zone
		var ring []byte
		if err := rows.Scan(&z.ID, &z.Name, &z.Kind, &z.Center.Lat, &z.Center.Lon, &z.Radius, &ring); err != nil {
			return nil, fmt.Errorf("alert: scan zone: %w", err)
		}
		if len(ring) > 0 {
			if err := json.Unmarshal(ring, &z.Ring); err != nil {
				return nil, fmt.Errorf("alert: zone %s ring: %w", z.ID, err)
			}
		}
		out = append(out, z)
	}
	return out, rows.Err()
}

func (p *PG) CreateZone(ctx context.Context, company, createdBy string, z geo.Zone) error {
	ring := z.Ring
	if ring == nil {
		ring = []geo.Point{}
	}
	raw, err := json.Marshal(ring)
	if err != nil {
		return fmt.Errorf("alert: encode ring: %w", err)
	}
	_, err = p.db.ExecContext(ctx,
		`INSERT INTO zones (id, company_id, name, kind, lat, lon, radius_m, ring, created_by)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		z.ID, company, z.Name, z.Kind, z.Center.Lat, z.Center.Lon, z.Radius, raw, createdBy)
	if err != nil {
		return fmt.Errorf("alert: create zone: %w", err)
	}
	return nil
}

// DeleteZone removes a zone only when it belongs to the company. A row that is not there and a
// row that belongs to someone else are the same answer.
func (p *PG) DeleteZone(ctx context.Context, company, id string) error {
	res, err := p.db.ExecContext(ctx, `DELETE FROM zones WHERE id = $1 AND company_id = $2`, id, company)
	if err != nil {
		return fmt.Errorf("alert: delete zone: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("alert: delete zone: %w", err)
	}
	if n == 0 {
		return ErrNoZone
	}
	return nil
}

func (p *PG) SaveAlert(ctx context.Context, a Alert) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO alerts (company_id, device_id, kind, zone_id, zone_name, at, lat, lon)
		 VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,''),$6,$7,$8)`,
		a.Company, a.Device, a.Kind, a.ZoneID, a.ZoneName, a.At.UTC(), a.Lat, a.Lon)
	if err != nil {
		return fmt.Errorf("alert: save alert: %w", err)
	}
	return nil
}

func (p *PG) Alerts(ctx context.Context, company string, limit int) ([]Alert, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, company_id, device_id, kind, COALESCE(zone_id,''), COALESCE(zone_name,''), at, lat, lon, seen
		 FROM alerts WHERE company_id = $1 ORDER BY at DESC, id DESC LIMIT $2`, company, limit)
	if err != nil {
		return nil, fmt.Errorf("alert: alerts: %w", err)
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		var at time.Time
		if err := rows.Scan(&a.ID, &a.Company, &a.Device, &a.Kind, &a.ZoneID, &a.ZoneName, &at, &a.Lat, &a.Lon, &a.Seen); err != nil {
			return nil, fmt.Errorf("alert: scan alert: %w", err)
		}
		a.At = at.UTC()
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *PG) MarkSeen(ctx context.Context, company string, id int64, devices []string) (bool, error) {
	// The device set sits in the WHERE clause rather than in a check before the update: the
	// database refuses the row instead of relying on the handler to have remembered the scope.
	res, err := p.db.ExecContext(ctx,
		`UPDATE alerts SET seen = true
		 WHERE company_id = $1 AND id = $2 AND device_id = ANY($3)`, company, id, devices)
	if err != nil {
		return false, fmt.Errorf("alert: mark seen: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("alert: mark seen: %w", err)
	}
	return n > 0, nil
}

func (p *PG) MarkAllSeen(ctx context.Context, company string, devices []string) (int64, error) {
	res, err := p.db.ExecContext(ctx,
		`UPDATE alerts SET seen = true
		 WHERE company_id = $1 AND device_id = ANY($2) AND NOT seen`, company, devices)
	if err != nil {
		return 0, fmt.Errorf("alert: mark all seen: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("alert: mark all seen: %w", err)
	}
	return n, nil
}

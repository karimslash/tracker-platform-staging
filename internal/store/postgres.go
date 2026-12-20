package store

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/lib/pq"

	"github.com/karim/tracker/internal/protocol"
)

type pgStore struct {
	db       *sql.DB
	mu       sync.Mutex
	posCount int64
	evCount  int64
}

// Connect opens the database, waits for it to answer and brings its schema up to date. It
// returns the handle as well as the store because more than one thing lives in this database
// now: positions, and the companies, people and sessions that decide who may read them.
func Connect(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, fmt.Errorf("postgres: cannot connect: %w", err)
	}
	if err := Migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// OpenPostgres connects and returns a Store. The listener and the HTTP server both use it;
// neither knows which store it holds.
func OpenPostgres(ctx context.Context, dsn string) (Store, error) {
	db, err := Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return NewPostgres(db), nil
}

// NewPostgres wraps a handle that is already connected and migrated.
func NewPostgres(db *sql.DB) Store {
	s := &pgStore{db: db}
	// Counters are read once and then kept in memory: /healthz must never turn into a
	// COUNT(*) over a table that grows forever.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = db.QueryRowContext(ctx, `SELECT count(*) FROM positions`).Scan(&s.posCount)
	_ = db.QueryRowContext(ctx, `SELECT count(*) FROM events`).Scan(&s.evCount)
	return s
}

func (s *pgStore) SavePosition(ctx context.Context, p protocol.Position, d protocol.Device) error {
	// device_ref is the name the client calls itself, so every store keys LastSeen the
	// same way; device_imei keeps the hardware identity beside it.
	ref := p.DeviceID
	if ref == "" {
		ref = d.IMEI
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO positions (device_imei, device_ref, protocol, lat, lon, speed_kmh, course,
		                       sats, accuracy_m, battery, valid, ignition, device_ts, raw)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		d.IMEI, ref, p.Protocol, p.Lat, p.Lon, p.SpeedKmh, p.Course,
		p.Sats, p.AccuracyM, p.Battery, p.Valid, p.Ignition, time.Unix(p.Timestamp, 0).UTC(), p.Raw)
	if err != nil {
		return fmt.Errorf("postgres: save position: %w", err)
	}
	s.mu.Lock()
	s.posCount++
	s.mu.Unlock()
	return nil
}

func (s *pgStore) SaveEvent(ctx context.Context, e Event) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO events (at, kind, device_ref, detail) VALUES ($1,$2,$3,$4)`,
		e.At.UTC(), e.Kind, e.Device, e.Detail)
	if err != nil {
		return fmt.Errorf("postgres: save event: %w", err)
	}
	s.mu.Lock()
	s.evCount++
	s.mu.Unlock()
	return nil
}

func (s *pgStore) Counts() (int64, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.posCount, s.evCount
}

// Recent reads the newest positions by the device's own timestamp, not by arrival time:
// a truck that was offline for days delivers its backlog in one burst, and the trail has
// to be drawn in the order it drove, not the order the packets happened to arrive.
// It reads from the database rather than from memory, so it is still correct after a restart. The interface has no error to report, so a failed read
// returns nothing and the caller's page simply shows no rows.
func (s *pgStore) Recent(limit int) []protocol.Position {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `
		SELECT protocol, device_ref, lat, lon, speed_kmh, course, sats, accuracy_m, battery,
		       valid, ignition, extract(epoch FROM device_ts)::bigint
		FROM positions ORDER BY device_ts DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []protocol.Position
	for rows.Next() {
		var p protocol.Position
		if err := rows.Scan(&p.Protocol, &p.DeviceID, &p.Lat, &p.Lon, &p.SpeedKmh, &p.Course,
			&p.Sats, &p.AccuracyM, &p.Battery, &p.Valid, &p.Ignition, &p.Timestamp); err != nil {
			return nil
		}
		out = append(out, p)
	}
	return out
}

// LastSeen reads the newest received_at per device from the database, so the offline
// rule survives a restart and covers devices that have not reported since the last boot.
func (s *pgStore) LastSeen() map[string]time.Time {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT device_ref, max(received_at) FROM positions GROUP BY device_ref`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var ref string
		var at time.Time
		if err := rows.Scan(&ref, &at); err != nil {
			return out
		}
		out[ref] = at.UTC()
	}
	return out
}

func (s *pgStore) Close() error { return s.db.Close() }

// PurgeDemoPositions removes synthetic rows left behind by an older demo route build. The
// WHERE clause names the IMEIs explicitly, so a bug in the caller cannot reach a real
// device's history.
func (s *pgStore) PurgeDemoPositions(ctx context.Context, imeis []string, keepProtocol string) (int64, error) {
	if len(imeis) == 0 {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM positions WHERE device_imei = ANY($1) AND protocol <> $2`,
		pq.Array(imeis), keepProtocol)
	if err != nil {
		return 0, fmt.Errorf("postgres: purge demo positions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, nil
	}
	s.mu.Lock()
	s.posCount -= n
	s.mu.Unlock()
	return n, nil
}

// Range reads one device's positions inside a period, oldest first. The order is by the
// device's own timestamp, not by arrival: a tracker that was offline delivers its backlog in a
// burst, and a daily report has to count it on the day it was driven.
func (s *pgStore) Range(ctx context.Context, deviceRef string, from, to time.Time, limit int) ([]protocol.Position, error) {
	if limit <= 0 || limit > 20000 {
		limit = 20000
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT protocol, device_ref, lat, lon, speed_kmh, course, sats, accuracy_m, battery,
		       valid, ignition, extract(epoch FROM device_ts)::bigint
		  FROM positions
		 WHERE device_ref = $1 AND device_ts >= $2 AND device_ts < $3
		 ORDER BY device_ts ASC
		 LIMIT $4`, deviceRef, from.UTC(), to.UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: range: %w", err)
	}
	defer rows.Close()
	var out []protocol.Position
	for rows.Next() {
		var p protocol.Position
		if err := rows.Scan(&p.Protocol, &p.DeviceID, &p.Lat, &p.Lon, &p.SpeedKmh, &p.Course,
			&p.Sats, &p.AccuracyM, &p.Battery, &p.Valid, &p.Ignition, &p.Timestamp); err != nil {
			return nil, fmt.Errorf("postgres: range: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

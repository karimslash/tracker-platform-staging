package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/karim/tracker/internal/protocol"
)

// TestPostgresRoundTrip runs only when a real database is configured. It is skipped
// rather than faked: a store test against a mock proves nothing about the SQL.
func TestPostgresRoundTrip(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set, no database to test against")
	}
	ctx := context.Background()
	st, err := OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	device := protocol.Device{IMEI: "201032188309001", ID: "karim-phone", Plate: "PHONE-1"}
	now := time.Now().UTC().Truncate(time.Second)
	p := protocol.Position{
		Protocol: "osmand", DeviceID: "karim-phone", Lat: 26.4207, Lon: 50.0888,
		SpeedKmh: 18.52, Course: 90, Valid: true, Timestamp: now.Unix(), Raw: []byte("test"),
		AccuracyM: 7.5, Battery: 64,
	}
	before, _ := st.Counts()
	if err := st.SavePosition(ctx, p, device); err != nil {
		t.Fatalf("save: %v", err)
	}
	after, _ := st.Counts()
	if after != before+1 {
		t.Fatalf("count went %d -> %d", before, after)
	}

	recent := st.Recent(5)
	if len(recent) == 0 {
		t.Fatal("recent is empty after a save")
	}
	got := recent[0]
	if got.Lat != p.Lat || got.Lon != p.Lon {
		t.Fatalf("read back %v,%v want %v,%v", got.Lat, got.Lon, p.Lat, p.Lon)
	}
	if got.AccuracyM != p.AccuracyM || got.Battery != p.Battery {
		t.Fatalf("accuracy/battery read back %v/%v, want %v/%v", got.AccuracyM, got.Battery, p.AccuracyM, p.Battery)
	}
	if got.Timestamp != p.Timestamp {
		t.Fatalf("timestamp %d want %d", got.Timestamp, p.Timestamp)
	}
	if err := st.SaveEvent(ctx, Event{At: now, Kind: "test", Device: "PHONE-1", Detail: "round trip"}); err != nil {
		t.Fatalf("save event: %v", err)
	}
}

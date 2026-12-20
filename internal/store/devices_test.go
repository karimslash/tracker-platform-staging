package store

import (
	"context"
	"os"
	"testing"

	"github.com/karim/tracker/internal/protocol"
)

// The device registry moves between a file and a table, so the round trip is worth asserting
// against a real database: the columns that decide who may see a device are exactly the ones a
// scan can silently drop.
func TestDevicesRoundTrip(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set, no database to test against")
	}
	ctx := context.Background()
	db, err := Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer db.Close()

	want := protocol.Device{IMEI: "999999000000001", ID: "round-trip", Plate: "TEST-1",
		Model: "GT06N", Owner: "test", Company: "round-trip-co", Group: "zone", Demo: true}
	if _, err := SeedDevicesInto(ctx, db, []protocol.Device{want}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// A second import must not run: it would undo a change made from the admin screen.
	again, err := SeedDevicesInto(ctx, db, []protocol.Device{{IMEI: "999999000000002"}})
	if err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if again != 0 {
		t.Fatalf("the second import wrote %d rows, want 0", again)
	}

	all, err := LoadDevices(ctx, db)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var got *protocol.Device
	for i := range all {
		if all[i].IMEI == want.IMEI {
			got = &all[i]
		}
		if all[i].IMEI == "999999000000002" {
			t.Fatal("the second import wrote a device")
		}
	}
	if got == nil {
		t.Fatal("the seeded device is not in the table")
	}
	if got.ID != want.ID || got.Company != want.Company || got.Group != want.Group || !got.Demo {
		t.Fatalf("round trip lost fields: %+v", *got)
	}
}

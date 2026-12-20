package alert

import (
	"context"
	"errors"
	"testing"

	"github.com/karim/tracker/internal/geo"
)

// The bug this guards: the server is built before the database connects, so a store that is
// only assigned later has to be reachable through the holder the server already holds.
func TestLazyIsEmptyThenServesTheInstalledStore(t *testing.T) {
	ctx := context.Background()
	l := NewLazy()
	if l.Ready() {
		t.Fatal("a fresh holder reports itself ready")
	}
	if _, err := l.Zones(ctx, "karim"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("before Set, Zones = %v, want ErrNotReady", err)
	}

	inner := NewMemory()
	l.Set(inner)
	if !l.Ready() {
		t.Fatal("after Set the holder is still not ready")
	}
	if err := l.CreateZone(ctx, "karim", "admin", geo.Zone{ID: "z1", Name: "المستودع", Kind: "circle"}); err != nil {
		t.Fatalf("create through the holder: %v", err)
	}
	zones, err := l.Zones(ctx, "karim")
	if err != nil || len(zones) != 1 {
		t.Fatalf("Zones through the holder = %v, %v", zones, err)
	}
	// The same rows are visible in the store that was installed, not a copy.
	if zones, _ := inner.Zones(ctx, "karim"); len(zones) != 1 {
		t.Fatal("the holder kept its own copy instead of delegating")
	}
}

package store

import (
	"context"
	"errors"
	"testing"

	"github.com/karim/tracker/internal/protocol"
)

// Before the database is attached every write must fail with ErrNotReady, not panic and
// not silently succeed, and reads must come back empty.
func TestLazyStoreRefusesUntilReady(t *testing.T) {
	l := NewLazy()
	if ready, _ := l.Ready(); ready {
		t.Fatal("a new lazy store reports ready")
	}
	err := l.SavePosition(context.Background(), protocol.Position{DeviceID: "x"}, protocol.Device{})
	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("save error = %v, want ErrNotReady", err)
	}
	if pos, ev := l.Counts(); pos != 0 || ev != 0 {
		t.Fatalf("counts = %d/%d before ready", pos, ev)
	}
	if got := l.Recent(5); len(got) != 0 {
		t.Fatalf("recent returned %d rows before ready", len(got))
	}

	mem := &Memory{}
	l.Set(mem)
	if ready, at := l.Ready(); !ready || at.IsZero() {
		t.Fatal("store did not become ready")
	}
	if err := l.SavePosition(context.Background(), protocol.Position{DeviceID: "x", Timestamp: 1}, protocol.Device{}); err != nil {
		t.Fatalf("save after ready: %v", err)
	}
	if len(mem.Positions) != 1 {
		t.Fatalf("the real store did not receive the write")
	}
}

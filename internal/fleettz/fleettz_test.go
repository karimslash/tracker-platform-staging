package fleettz

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoadResolvesTheFleetZone(t *testing.T) {
	loc := Load(Default, nil)
	if loc.String() != Default {
		t.Fatalf("Load(%q) = %q, want %q", Default, loc.String(), Default)
	}
	if _, offset := time.Date(2026, 12, 20, 12, 0, 0, 0, loc).Zone(); offset != 3*3600 {
		t.Fatalf("offset is %d seconds, want 10800", offset)
	}
}

func TestUnknownNameFallsBackToUTC(t *testing.T) {
	if got := Load("Not/AZone", nil); got != time.UTC {
		t.Fatalf("Load of an unknown name = %q, want UTC", got.String())
	}
}

// This one is a guard, and it is the only check here that means anything on a machine without
// the system timezone database: every other assertion above also passes on a developer machine
// that has tzdata, which is exactly how the server ran in UTC without anyone noticing. Deleting
// the import must fail a test, not just look harmless.
func TestTimezoneDatabaseIsImported(t *testing.T) {
	src, err := os.ReadFile("fleettz.go")
	if err != nil {
		t.Fatalf("read fleettz.go: %v", err)
	}
	if !strings.Contains(string(src), `_ "time/tzdata"`) {
		t.Fatal(`fleettz.go does not import _ "time/tzdata": the fleet calendar will be UTC on the deployed image`)
	}
}

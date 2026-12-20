package protocol

import (
	"os"
	"path/filepath"
	"testing"
)

// A device is reachable by its hardware IMEI and by the name an HTTP client types for
// itself. Both have to resolve to the same record, or a phone and a tracker become two
// different vehicles on the map.
func TestRegistryLookupByIDAndIMEI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "devices.json")
	body := `[
	  {"imei":"201032188309001","id":"karim-phone","plate":"PHONE-1"},
	  {"imei":"201032188309002","id":"brother-phone","plate":"PHONE-2"},
	  {"imei":"869999000000101","plate":"GT06-1"}
	]`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := LoadRegistry(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, tc := range []struct{ key, plate string }{
		{"karim-phone", "PHONE-1"},
		{"brother-phone", "PHONE-2"},
		{"201032188309002", "PHONE-2"},
		{"869999000000101", "GT06-1"},
	} {
		d, ok := reg.Get(tc.key)
		if !ok {
			t.Fatalf("%s not found", tc.key)
		}
		if d.Plate != tc.plate {
			t.Fatalf("%s resolved to %q, want %q", tc.key, d.Plate, tc.plate)
		}
	}
	if _, ok := reg.Get("someone-else"); ok {
		t.Fatal("an unregistered id resolved")
	}
}

// The device list must not depend on the order the registry happened to be filled, because a
// map does not keep one: without a sort the fleet reshuffles on every request.
func TestAllIsStable(t *testing.T) {
	a, b := NewRegistry(), NewRegistry()
	a.Add(Device{IMEI: "3", Plate: "c"})
	a.Add(Device{IMEI: "1", Plate: "a"})
	a.Add(Device{IMEI: "2", Plate: "b"})
	b.Add(Device{IMEI: "2", Plate: "b"})
	b.Add(Device{IMEI: "3", Plate: "c"})
	b.Add(Device{IMEI: "1", Plate: "a"})
	la, lb := a.All(), b.All()
	if len(la) != 3 || len(lb) != 3 {
		t.Fatalf("got %d and %d devices", len(la), len(lb))
	}
	for i := range la {
		if la[i].IMEI != lb[i].IMEI {
			t.Fatalf("order differs at %d: %s vs %s", i, la[i].IMEI, lb[i].IMEI)
		}
	}
	if la[0].IMEI != "1" || la[2].IMEI != "3" {
		t.Fatalf("not sorted by key: %s %s %s", la[0].IMEI, la[1].IMEI, la[2].IMEI)
	}
}

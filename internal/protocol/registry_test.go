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

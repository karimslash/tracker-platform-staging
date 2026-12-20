package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// The deployed image is alpine without tzdata, so the fleet timezone only resolves because the
// binary carries it. That failure is invisible in development, where the system has tzdata:
// Asia/Riyadh resolves here either way, and reports quietly switch to UTC on the server. This
// test reads the source for the import so the guarantee cannot disappear unnoticed.
func TestFleetTimezoneIsEmbedded(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if !strings.Contains(string(src), `_ "time/tzdata"`) {
		t.Fatal(`main.go does not import _ "time/tzdata": the fleet timezone will fall back to UTC on the deployed image`)
	}
	loc, err := time.LoadLocation("Asia/Riyadh")
	if err != nil {
		t.Fatalf("Asia/Riyadh does not resolve: %v", err)
	}
	if _, offset := time.Date(2026, 12, 20, 12, 0, 0, 0, loc).Zone(); offset != 3*3600 {
		t.Fatalf("Asia/Riyadh offset is %d, want 10800", offset)
	}
}

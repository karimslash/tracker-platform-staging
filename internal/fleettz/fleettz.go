// Package fleettz carries the timezone database inside the binary.
//
// The deployed images are alpine without the tzdata package, so time.LoadLocation("Asia/Riyadh")
// fails there. Any code that then falls back to UTC quietly cuts report days at the wrong
// midnight - the live service did exactly that, reporting timezone UTC while the code asked for
// Riyadh. Importing time/tzdata embeds the database (about 450 KB) and the lookup works anywhere.
//
// The failure cannot happen on a machine that has tzdata, which is why the test next to this
// file both hides the system database and checks the import is still here.
package fleettz

import (
	"log/slog"
	"time"

	_ "time/tzdata"
)

// Default is the fleet calendar when FLEET_TZ is unset: Saudi Arabia, where the fleet drives.
const Default = "Asia/Riyadh"

// Load returns the named location, and UTC with a warning when the name is unknown.
func Load(name string, log *slog.Logger) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		if log != nil {
			log.Warn("unknown timezone, falling back to UTC", "tz", name, "err", err)
		}
		return time.UTC
	}
	return loc
}

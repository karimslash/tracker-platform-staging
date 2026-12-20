package auth

import (
	"encoding/json"
	"os"
	"testing"
)

// The staging fleet and the staging accounts have to agree with each other. A device list and
// a user list that drift apart produce the worst demo there is: a role that signs in and sees
// an empty screen, or a role that sees everything, which flattens the one idea the permission
// model exists to show.
//
// These assertions are relations, not counts, so adding a vehicle to the registry tomorrow
// does not fail them. What they refuse is the shape changing: a role with nothing to look at,
// or a role that sees as much as the role above it.

type seedDevice struct {
	IMEI    string `json:"imei"`
	ID      string `json:"id"`
	Plate   string `json:"plate"`
	Company string `json:"company"`
	Group   string `json:"group"`
	Demo    bool   `json:"demo"`
}

func loadSeedFleet(t *testing.T) []seedDevice {
	t.Helper()
	raw, err := os.ReadFile("../../deploy/devices.json")
	if err != nil {
		t.Fatalf("read the staging fleet: %v", err)
	}
	var fleet []seedDevice
	if err := json.Unmarshal(raw, &fleet); err != nil {
		t.Fatalf("parse the staging fleet: %v", err)
	}
	if len(fleet) == 0 {
		t.Fatal("the staging fleet is empty")
	}
	return fleet
}

// visible returns the devices a user may see, by the same rule the handlers use.
func visible(u *User, fleet []seedDevice) []seedDevice {
	out := make([]seedDevice, 0, len(fleet))
	for _, d := range fleet {
		if u.Allows(DeviceScope{Company: d.Company, Group: d.Group}, d.key()) {
			out = append(out, d)
		}
	}
	return out
}

// key mirrors protocol.Device.Key: the id when the device has one, the IMEI otherwise.
func (d seedDevice) key() string {
	if d.ID != "" {
		return d.ID
	}
	return d.IMEI
}

func byRole(t *testing.T, fleet []seedDevice) map[Role]*User {
	t.Helper()
	users, err := SeedUsers()
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}
	// One account per role is named after its role; anything else (the demo guest) is a
	// deliberate second account and is tested on its own terms.
	out := map[Role]*User{}
	for _, u := range users {
		if u.Username != string(u.Role) {
			continue
		}
		out[u.Role] = u
	}
	for _, r := range AllRoles() {
		if out[r] == nil {
			t.Fatalf("no staging account holds the role %s", r)
		}
	}
	return out
}

func TestSeedEveryRoleSeesSomething(t *testing.T) {
	fleet := loadSeedFleet(t)
	users := byRole(t, fleet)
	for _, r := range AllRoles() {
		got := visible(users[r], fleet)
		if len(got) == 0 {
			t.Errorf("%s signs in and sees an empty fleet", r)
		}
	}
}

func TestSeedEveryRoleButAdminSeesADemoVehicle(t *testing.T) {
	fleet := loadSeedFleet(t)
	users := byRole(t, fleet)
	for _, r := range AllRoles() {
		if r == RoleAdmin {
			continue
		}
		demo := 0
		for _, d := range visible(users[r], fleet) {
			if d.Demo {
				demo++
			}
		}
		if demo == 0 {
			t.Errorf("%s sees no demo vehicle, so its fleet looks dead", r)
		}
	}
}

func TestSeedScopingIsNotFlattened(t *testing.T) {
	fleet := loadSeedFleet(t)
	users := byRole(t, fleet)

	// A supervisor runs one group inside one company, so it must see strictly less than the
	// manager of that company. If these two ever match, the permission model has been reduced
	// to decoration.
	manager := len(visible(users[RoleManager], fleet))
	for _, r := range []Role{RoleSupervisor, RoleDispatcher, RoleClient, RoleViewer} {
		if n := len(visible(users[r], fleet)); n >= manager {
			t.Errorf("%s sees %d devices, the manager sees %d: the scope rule has been flattened", r, n, manager)
		}
	}
	if admin, all := len(visible(users[RoleAdmin], fleet)), len(fleet); admin != all {
		t.Errorf("admin sees %d of %d devices", admin, all)
	}
}

func TestSeedClientAndViewerSeeOnlyWhatWasAssigned(t *testing.T) {
	fleet := loadSeedFleet(t)
	users := byRole(t, fleet)
	for _, r := range []Role{RoleClient, RoleViewer} {
		assigned := map[string]bool{}
		for _, id := range users[r].Devices {
			assigned[id] = true
		}
		if len(assigned) == 0 {
			t.Fatalf("%s has no device assigned", r)
		}
		for _, d := range visible(users[r], fleet) {
			if !assigned[d.key()] {
				t.Errorf("%s sees %s, which was never assigned to it", r, d.key())
			}
		}
		if n := len(visible(users[r], fleet)); n != len(assigned) {
			t.Errorf("%s was assigned %d devices and sees %d", r, len(assigned), n)
		}
	}
}

// The demo vehicles belong to a company and a group like any other vehicle. This asserts the
// other half of the agreement: the supervisor's group actually contains them, so the demo
// fleet is what that role looks at rather than an orphan nobody can see.
func TestSeedDemoFleetSitsInASupervisedGroup(t *testing.T) {
	fleet := loadSeedFleet(t)
	users := byRole(t, fleet)
	sup := users[RoleSupervisor]
	if sup.Company == "" || sup.Group == "" {
		t.Fatalf("the supervisor has no company or group, so its scope is everything in the company")
	}
	seen := 0
	for _, d := range visible(sup, fleet) {
		if d.Demo {
			seen++
		}
	}
	if seen == 0 {
		t.Errorf("no demo vehicle sits in company %q group %q", sup.Company, sup.Group)
	}
}

// The guest account handed to someone outside the company must never be able to see a real
// vehicle, its history, or its name. This is the one account that leaves the building, so the
// rule is asserted rather than assumed: everything it can reach is flagged demo.
func TestSeedGuestAccountSeesOnlyDemoDevices(t *testing.T) {
	fleet := loadSeedFleet(t)
	users, err := SeedUsers()
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}
	var guest *User
	for _, u := range users {
		if u.Username == "partner" {
			guest = u
		}
	}
	if guest == nil {
		t.Fatal("there is no partner guest account")
	}
	if guest.Role != RoleViewer {
		t.Errorf("the guest holds the role %s, so it is not read-only", guest.Role)
	}
	got := visible(guest, fleet)
	if len(got) == 0 {
		t.Fatal("the guest sees nothing at all")
	}
	for _, d := range got {
		if !d.Demo {
			t.Errorf("the guest can see %s, which is a real device", d.key())
		}
	}
	if len(got) != 6 {
		t.Errorf("the guest sees %d devices; the fleet has %d, of which 2 are real", len(got), len(fleet))
	}
}

// The accounts handed out for a demonstration carry the same rule as the guest: whatever they
// can reach is synthetic. One test per account, because a demo account that quietly sees a
// real vehicle is the same failure as the guest seeing one.
func TestSeedDemoAccountsSeeOnlyDemoDevices(t *testing.T) {
	fleet := loadSeedFleet(t)
	users, err := SeedUsers()
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}
	seen := 0
	for _, u := range users {
		if len(u.Username) < 5 || u.Username[:5] != "demo-" {
			continue
		}
		seen++
		got := visible(u, fleet)
		if len(got) == 0 {
			t.Errorf("%s signs in and sees nothing", u.Username)
		}
		for _, d := range got {
			if !d.Demo {
				t.Errorf("%s can see %s, which is a real device", u.Username, d.key())
			}
		}
	}
	if seen < 5 {
		t.Fatalf("found %d demo accounts, want at least 5", seen)
	}
}

// A demo account must see what its role sees, no more: the point of handing out five accounts
// is that the roles differ, and an account that flattens the difference wastes the demonstration.
func TestSeedDemoAccountsMirrorTheirRole(t *testing.T) {
	fleet := loadSeedFleet(t)
	users, err := SeedUsers()
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}
	canonical := map[string]*User{}
	for _, u := range users {
		if u.Username == string(u.Role) {
			canonical[u.Username] = u
		}
	}
	for _, u := range users {
		if len(u.Username) < 5 || u.Username[:5] != "demo-" {
			continue
		}
		base := canonical[string(u.Role)]
		if base == nil {
			t.Fatalf("no canonical account for the role %s", u.Role)
		}
		if len(visible(u, fleet)) != len(visible(base, fleet)) {
			t.Errorf("%s sees %d devices, the %s role sees %d", u.Username, len(visible(u, fleet)), u.Role, len(visible(base, fleet)))
		}
	}
}

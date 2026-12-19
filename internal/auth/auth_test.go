package auth

import (
	"testing"
	"time"
)

// The permission table is policy, so it is written out here as a table and compared exactly.
// If someone adds a capability to a role by accident, this test says which cell changed.
func TestCapabilityMatrix(t *testing.T) {
	caps := []Capability{CapPositions, CapTrips, CapCommands, CapUsers, CapDevices, CapTenants}
	want := map[Role]map[Capability]bool{
		RoleAdmin:      {CapPositions: true, CapTrips: true, CapCommands: true, CapUsers: true, CapDevices: true, CapTenants: true},
		RoleManager:    {CapPositions: true, CapTrips: true, CapCommands: true, CapUsers: true, CapDevices: true, CapTenants: false},
		RoleSupervisor: {CapPositions: true, CapTrips: true, CapCommands: true, CapUsers: false, CapDevices: false, CapTenants: false},
		RoleDispatcher: {CapPositions: true, CapTrips: true, CapCommands: true, CapUsers: false, CapDevices: false, CapTenants: false},
		RoleClient:     {CapPositions: true, CapTrips: true, CapCommands: false, CapUsers: false, CapDevices: false, CapTenants: false},
		RoleViewer:     {CapPositions: true, CapTrips: true, CapCommands: false, CapUsers: false, CapDevices: false, CapTenants: false},
	}
	if len(want) != len(AllRoles()) {
		t.Fatalf("the matrix covers %d roles, AllRoles has %d", len(want), len(AllRoles()))
	}
	for _, role := range AllRoles() {
		u := &User{Role: role}
		for _, c := range caps {
			if got := u.Can(c); got != want[role][c] {
				t.Errorf("%s / %s = %v, want %v", role, c, got, want[role][c])
			}
		}
	}
	// A user we never built grants nothing.
	var nobody *User
	if nobody.Can(CapPositions) {
		t.Fatal("a nil user was granted a capability")
	}
}

// Scope is the half of the model that matters most: a client must not see another fleet's
// vehicle, and a manager must not see another company's.
func TestScopeRules(t *testing.T) {
	karim := DeviceScope{Company: "karim", Group: "demo"}
	other := DeviceScope{Company: "other", Group: "demo"}
	karimOtherGroup := DeviceScope{Company: "karim", Group: "jeddah"}

	cases := []struct {
		name    string
		user    *User
		scope   DeviceScope
		device  string
		allowed bool
	}{
		{"admin sees any company", &User{Role: RoleAdmin}, other, "x", true},
		{"manager sees own company", &User{Role: RoleManager, Company: "karim"}, karim, "a", true},
		{"manager blind to other company", &User{Role: RoleManager, Company: "karim"}, other, "x", false},
		{"supervisor sees own group", &User{Role: RoleSupervisor, Company: "karim", Group: "demo"}, karim, "a", true},
		{"supervisor blind to other group", &User{Role: RoleSupervisor, Company: "karim", Group: "demo"}, karimOtherGroup, "b", false},
		{"dispatcher blind to other company", &User{Role: RoleDispatcher, Company: "karim", Group: "demo"}, other, "x", false},
		{"client sees assigned device", &User{Role: RoleClient, Devices: []string{"a"}}, karim, "a", true},
		{"client blind to unassigned device", &User{Role: RoleClient, Devices: []string{"a"}}, karim, "b", false},
		{"client blind to another company even if listed", &User{Role: RoleClient, Devices: []string{"x"}}, other, "y", false},
		{"viewer sees assigned device", &User{Role: RoleViewer, Devices: []string{"a"}}, karim, "a", true},
		{"viewer blind to everything else", &User{Role: RoleViewer, Devices: []string{"a"}}, karim, "b", false},
		{"manager with no company sees nothing", &User{Role: RoleManager}, karim, "a", false},
	}
	for _, c := range cases {
		if got := c.user.Allows(c.scope, c.device); got != c.allowed {
			t.Errorf("%s: Allows = %v, want %v", c.name, got, c.allowed)
		}
	}
}

func TestPasswordHashingAndVerification(t *testing.T) {
	a, err := HashPassword("correct horse", "", 0)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	b, err := HashPassword("correct horse", "", 0)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if a == b {
		t.Fatal("two hashes of the same password are identical: the salt is not doing its job")
	}
	u := &User{Salt: "fixed-salt", Iterations: 1000}
	u.Hash, err = HashPassword("correct horse", u.Salt, u.Iterations)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !CheckPassword(u, "correct horse") {
		t.Fatal("the right password was refused")
	}
	if CheckPassword(u, "correct horse ") || CheckPassword(u, "Correct horse") {
		t.Fatal("a different password was accepted")
	}
	if CheckPassword(&User{}, "anything") {
		t.Fatal("a user with no hash accepted a password")
	}
}

func TestSessionsLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	m := NewMemory([]*User{{ID: "u1", Username: "client", Role: RoleClient}})
	m.SetClock(func() time.Time { return now })

	s, err := m.CreateSession("u1", time.Hour)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if len(s.Token) < 32 {
		t.Fatalf("token is too short to be unguessable: %d chars", len(s.Token))
	}
	u, err := m.SessionUser(s.Token)
	if err != nil || u.ID != "u1" {
		t.Fatalf("session did not resolve: %v", err)
	}
	if _, err := m.SessionUser(""); err != ErrNoSession {
		t.Fatalf("empty token error = %v", err)
	}
	if _, err := m.SessionUser("not-a-token"); err != ErrSessionExpired {
		t.Fatalf("unknown token error = %v", err)
	}
	// Time moves past the expiry: the session must stop working without anyone deleting it.
	now = now.Add(2 * time.Hour)
	if _, err := m.SessionUser(s.Token); err == nil {
		t.Fatal("an expired session still resolved")
	}
	s2, _ := m.CreateSession("u1", time.Hour)
	if err := m.DeleteSession(s2.Token); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := m.SessionUser(s2.Token); err == nil {
		t.Fatal("a deleted session still resolved")
	}
}

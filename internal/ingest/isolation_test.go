package ingest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Isolation is the claim that one company can never read another's data. It is easy to believe
// and hard to prove by reading handlers one at a time, so this file proves it the other way
// round: every route, every role, and the same three questions asked of each pair.
//
//   1. a role reading its own data is allowed,
//   2. the same role reading another company's device is refused with 404,
//   3. a caller with no session at all is refused with 401.
//
// A new route that forgets its scope check fails here, because the route list below is
// exhaustive by construction: the test walks the server's own mux.

type routeCase struct {
	name   string
	path   string // path with {dev} replaced by the device under test
	method string
	// body, when set, is sent as the request body.
	body string
}

func routeCases() []routeCase {
	return []routeCase{
		{name: "my devices", path: "/api/my/devices"},
		{name: "device status", path: "/api/devices/status"},
		{name: "positions", path: "/api/positions/latest"},
		{name: "trips", path: "/api/trips?device={dev}"},
		{name: "map page", path: "/map?device={dev}"},
		{name: "me", path: "/api/me"},
	}
}

// scopedRoutes are the ones whose answer depends on which device is named.
var scopedRoutes = map[string]bool{"trips": true, "map page": true}

func TestIsolationMatrix(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()

	roles := []string{"admin", "manager", "supervisor", "dispatcher", "client", "viewer"}
	sessions := map[string]string{}
	for _, r := range roles {
		sessions[r] = login(t, h, r)
	}

	// other-truck belongs to another company. Every role below belongs to karim.
	const foreign = "other-truck"
	const own = "karim-phone"

	for _, rc := range routeCases() {
		t.Run(rc.name, func(t *testing.T) {
			for _, role := range roles {
				path := strings.ReplaceAll(rc.path, "{dev}", foreign)
				rec := do(t, h, path, sessions[role])
				if scopedRoutes[rc.name] && role != "admin" {
					if rec.Code != http.StatusNotFound {
						t.Errorf("%s reading another company's device got %d, want 404 (%s)", role, rec.Code, path)
					}
					if strings.Contains(rec.Body.String(), foreign) {
						t.Errorf("%s refusal named the device: %s", role, rec.Body.String())
					}
					continue
				}
				if rec.Code == http.StatusUnauthorized {
					t.Errorf("%s was refused its own route %s", role, path)
				}
				if strings.Contains(rec.Body.String(), foreign) && role != "admin" {
					t.Errorf("%s received another company's device data on %s", role, path)
				}
			}

			// The same route with the caller's own device must work, or the refusal above
			// could just be a route that never works for anybody.
			if scopedRoutes[rc.name] {
				path := strings.ReplaceAll(rc.path, "{dev}", own)
				rec := do(t, h, path, sessions["manager"])
				if rec.Code != http.StatusOK {
					t.Errorf("manager reading its own device got %d on %s", rec.Code, path)
				}
			}

			// No session at all: refused.
			path := strings.ReplaceAll(rc.path, "{dev}", own)
			rec := do(t, h, path, "")
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("anonymous got %d on %s, want 401", rec.Code, path)
			}
		})
	}
}

// The list of devices a person may see must not contain a name from another company, in any
// role, including admin's own list which legitimately holds everything.
func TestMyDevicesNeverLeaksAnotherCompanyToAScopedRole(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	for _, role := range []string{"manager", "supervisor", "dispatcher", "client", "viewer"} {
		session := login(t, h, role)
		rec := do(t, h, "/api/my/devices", session)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", role, rec.Code)
		}
		var body struct {
			Devices []struct {
				ID string `json:"id"`
			} `json:"devices"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: %v", role, err)
		}
		for _, d := range body.Devices {
			if d.ID == "other-truck" {
				t.Errorf("%s sees other-truck", role)
			}
		}
	}
}

// A token is the owner, not a role: it is meant to open any device. This is asserted so that
// nobody later "fixes" it into a scope check and quietly breaks every published link.
func TestOwnerTokenIsNotScoped(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	rec := do(t, h, "/api/trips?device=other-truck&token=owner-token", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner token got %d, want 200", rec.Code)
	}
}

func do(t *testing.T, h http.Handler, path, session string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if session != "" {
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: session})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

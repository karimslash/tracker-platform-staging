package ingest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/karim/tracker/internal/alert"
	"github.com/karim/tracker/internal/geo"
	"github.com/karim/tracker/internal/protocol"
)

// alertServer is the panel fixture with a zone store and an engine, and a clock the test owns.
func alertServer(t *testing.T) (*Server, *alert.Memory) {
	t.Helper()
	s, _ := newPanelServer(t)
	zones := alert.NewMemory()
	engine := alert.NewEngine()
	engine.SetClock(func() time.Time { return time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC) })
	s.Zones = zones
	s.Engine = engine
	return s, zones
}

func TestZoneValidation(t *testing.T) {
	cases := []struct {
		name    string
		body    zoneBody
		wantErr bool
	}{
		{"circle", zoneBody{Name: "المستودع", Kind: "circle", Lat: 24.7, Lon: 46.6, RadiusM: 400}, false},
		{"no name", zoneBody{Kind: "circle", Lat: 24.7, Lon: 46.6, RadiusM: 400}, true},
		{"tiny radius", zoneBody{Name: "x", Kind: "circle", Lat: 24.7, Lon: 46.6, RadiusM: 10}, true},
		{"huge radius", zoneBody{Name: "x", Kind: "circle", Lat: 24.7, Lon: 46.6, RadiusM: 90000}, true},
		{"zero coordinates", zoneBody{Name: "x", Kind: "circle", Lat: 0, Lon: 0, RadiusM: 400}, true},
		{"polygon", zoneBody{Name: "حي", Kind: "polygon", Ring: []geo.Point{{Lat: 24.7, Lon: 46.6}, {Lat: 24.71, Lon: 46.61}, {Lat: 24.72, Lon: 46.6}}}, false},
		{"two-point polygon", zoneBody{Name: "حي", Kind: "polygon", Ring: []geo.Point{{Lat: 24.7, Lon: 46.6}, {Lat: 24.71, Lon: 46.61}}}, true},
		{"unknown kind", zoneBody{Name: "x", Kind: "blob"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, problem := validateZone(c.body)
			if c.wantErr && problem == "" {
				t.Fatal("accepted, want a refusal")
			}
			if !c.wantErr && problem != "" {
				t.Fatalf("refused: %s", problem)
			}
		})
	}
}

// The whole path: a zone is drawn over the HTTP API, a position arrives for a vehicle inside
// it, and an alert exists. This is the behaviour the screen claims.
func TestZoneFiresAnAlertOnArrival(t *testing.T) {
	s, zones := alertServer(t)
	h := s.Handler()
	manager := login(t, h, "manager")

	body := `{"name":"المستودع","kind":"circle","lat":30.1,"lon":31.1,"radius_m":500}`
	rec := post(t, h, "/api/zones", manager, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create zone = %d %s", rec.Code, rec.Body.String())
	}

	// karim-phone is registered at company karim and sits at 30.1/31.1 in the fixture.
	d, _ := s.Reg.Get("karim-phone")
	s.observeDevice(t.Context(), d, protocol.Position{DeviceID: "karim-phone", Lat: 30.1, Lon: 31.1})

	list, err := zones.Alerts(t.Context(), "karim", 10)
	if err != nil {
		t.Fatalf("alerts: %v", err)
	}
	if len(list) != 1 || list[0].Kind != alert.KindEnter || list[0].ZoneName != "المستودع" {
		t.Fatalf("alerts = %+v, want one arrival at المستودع", list)
	}

	// A second position inside must not add a second alert.
	s.observeDevice(t.Context(), d, protocol.Position{DeviceID: "karim-phone", Lat: 30.1001, Lon: 31.1001})
	if list, _ := zones.Alerts(t.Context(), "karim", 10); len(list) != 1 {
		t.Fatalf("a second sample inside fired again: %+v", list)
	}

	// Leaving the zone is its own alert.
	s.observeDevice(t.Context(), d, protocol.Position{DeviceID: "karim-phone", Lat: 30.30, Lon: 31.30})
	list, _ = zones.Alerts(t.Context(), "karim", 10)
	if len(list) != 2 || list[0].Kind != alert.KindExit {
		t.Fatalf("after leaving, alerts = %+v, want an exit on top", list)
	}
}

func TestZoneBelongsToTheCallersCompany(t *testing.T) {
	s, _ := alertServer(t)
	h := s.Handler()
	manager := login(t, h, "manager")
	body := `{"name":"دائرتي","kind":"circle","lat":30.1,"lon":31.1,"radius_m":500}`
	if rec := post(t, h, "/api/zones", manager, body); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	rec := get(t, h, "/api/zones", manager)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "دائرتي") {
		t.Fatalf("manager zones = %d %s", rec.Code, rec.Body.String())
	}
	// An administrator asking about another company sees nothing of it.
	admin := login(t, h, "admin")
	rec = get(t, h, "/api/zones?company=other", admin)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "دائرتي") {
		t.Fatalf("admin reading company other = %d %s", rec.Code, rec.Body.String())
	}
	// A client cannot draw zones at all.
	client := login(t, h, "client")
	if rec := post(t, h, "/api/zones", client, body); rec.Code != http.StatusForbidden {
		t.Fatalf("client created a zone: %d", rec.Code)
	}
}

func TestDeletingAnotherCompanysZoneIsNotFound(t *testing.T) {
	s, zones := alertServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")
	rec := post(t, h, "/api/zones?company=other", admin,
		`{"name":"آخر","kind":"circle","lat":30.2,"lon":31.2,"radius_m":500}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin create for other = %d %s", rec.Code, rec.Body.String())
	}
	id := zoneIDFrom(t, rec.Body.String())
	manager := login(t, h, "manager")
	if rec := del(t, h, "/api/zones/"+id, manager); rec.Code != http.StatusNotFound {
		t.Fatalf("deleting another company's zone = %d, want 404", rec.Code)
	}
	if list, _ := zones.Zones(t.Context(), "other"); len(list) != 1 {
		t.Fatal("the other company's zone was deleted")
	}
	// The 404 above is about ownership, not about deletion being broken: the manager can
	// delete his own zone.
	own := post(t, h, "/api/zones", manager,
		`{"name":"دائرتي","kind":"circle","lat":30.1,"lon":31.1,"radius_m":500}`)
	if own.Code != http.StatusCreated {
		t.Fatalf("manager create = %d %s", own.Code, own.Body.String())
	}
	if rec := del(t, h, "/api/zones/"+zoneIDFrom(t, own.Body.String()), manager); rec.Code != http.StatusOK {
		t.Fatalf("deleting his own zone = %d %s", rec.Code, rec.Body.String())
	}
	if list, _ := zones.Zones(t.Context(), "karim"); len(list) != 0 {
		t.Fatalf("his own zone survived deletion: %+v", list)
	}
}

func TestAlertsHideDevicesTheCallerCannotSee(t *testing.T) {
	s, zones := alertServer(t)
	h := s.Handler()
	_ = zones.SaveAlert(t.Context(), alert.Alert{
		Company: "karim", Device: "karim-van", Kind: alert.KindEnter, ZoneName: "المستودع",
	})
	_ = zones.SaveAlert(t.Context(), alert.Alert{
		Company: "karim", Device: "karim-phone", Kind: alert.KindExit, ZoneName: "المستودع",
	})
	client := login(t, h, "client")
	rec := get(t, h, "/api/alerts", client)
	if rec.Code != http.StatusOK {
		t.Fatalf("client alerts = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "karim-van") {
		t.Fatalf("the client saw another vehicle's alert: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "karim-phone") {
		t.Fatalf("the client did not see his own vehicle's alert: %s", rec.Body.String())
	}
}

// del is a real DELETE. The existing do() helper is a GET, and using it here would have made the
// test pass on a route that does not exist instead of on the rule it claims to check.
func del(t *testing.T, h http.Handler, path, session string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	if session != "" {
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: session})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func zoneIDFrom(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `"id":"`)
	if i < 0 {
		t.Fatalf("no zone id in %s", body)
	}
	rest := body[i+6:]
	j := strings.Index(rest, `"`)
	return rest[:j]
}

// alertRow is the screen's view of one alert: what happened, to which vehicle, where, when,
// and whether the company has read it.
type alertRow struct {
	ID       int64  `json:"id"`
	Device   string `json:"device"`
	Plate    string `json:"plate"`
	Kind     string `json:"kind"`
	ZoneName string `json:"zone_name"`
	Seen     bool   `json:"seen"`
}

func listAlerts(t *testing.T, h http.Handler, path, token string) ([]alertRow, int) {
	t.Helper()
	rec := get(t, h, path, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
	}
	var out struct {
		Alerts []alertRow `json:"alerts"`
		Unseen int        `json:"unseen"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode alerts: %v (%s)", err, rec.Body.String())
	}
	return out.Alerts, out.Unseen
}

// firePosition pushes a position through the same path a report takes, so the alert is
// created by the product and not by the test writing rows directly.
func firePosition(t *testing.T, s *Server, device string, lat, lon float64) {
	t.Helper()
	d, ok := s.Reg.Get(device)
	if !ok {
		t.Fatalf("device %s is not registered in the fixture", device)
	}
	s.observeDevice(t.Context(), d, protocol.Position{DeviceID: device, Lat: lat, Lon: lon})
}

// The list is what the screen draws: a plate instead of a bare device key, and a count of what
// has not been read yet.
func TestAlertsCarryPlateAndUnseenCount(t *testing.T) {
	s, _ := alertServer(t)
	h := s.Handler()
	manager := login(t, h, "manager")
	if rec := post(t, h, "/api/zones", manager,
		`{"name":"المستودع","kind":"circle","lat":30.1,"lon":31.1,"radius_m":500}`); rec.Code != http.StatusCreated {
		t.Fatalf("create zone = %d %s", rec.Code, rec.Body.String())
	}
	firePosition(t, s, "karim-phone", 30.1, 31.1)

	rows, unseen := listAlerts(t, h, "/api/alerts", manager)
	if len(rows) != 1 || unseen != 1 {
		t.Fatalf("rows=%+v unseen=%d, want one unseen alert", rows, unseen)
	}
	if rows[0].Plate != "PHONE-1" || rows[0].ZoneName != "المستودع" || rows[0].Kind != alert.KindEnter {
		t.Fatalf("row = %+v, want the plate, the zone and an arrival", rows[0])
	}

	rec := post(t, h, "/api/alerts/"+strconv.FormatInt(rows[0].ID, 10)+"/seen", manager, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("mark seen = %d %s", rec.Code, rec.Body.String())
	}
	rows, unseen = listAlerts(t, h, "/api/alerts", manager)
	if unseen != 0 || len(rows) != 1 || !rows[0].Seen {
		t.Fatalf("after marking, unseen=%d rows=%+v", unseen, rows)
	}
}

// Marking seen obeys the same scope the list obeys. A person who cannot read an alert cannot
// clear it either, and the answer is "not found" rather than "forbidden": whether the alert
// belongs to someone else is not their business.
func TestMarkingSeenIsScopedToVisibleDevices(t *testing.T) {
	s, _ := alertServer(t)
	h := s.Handler()
	manager := login(t, h, "manager")
	// One circle wide enough to hold both vehicles, so each device produces its own alert.
	if rec := post(t, h, "/api/zones", manager,
		`{"name":"المنطقة","kind":"circle","lat":30.15,"lon":31.15,"radius_m":20000}`); rec.Code != http.StatusCreated {
		t.Fatalf("create zone = %d %s", rec.Code, rec.Body.String())
	}
	firePosition(t, s, "karim-phone", 30.1, 31.1) // group demo
	firePosition(t, s, "karim-van", 30.2, 31.2)   // group jeddah

	rows, unseen := listAlerts(t, h, "/api/alerts", manager)
	if len(rows) != 2 || unseen != 2 {
		t.Fatalf("manager sees %d alerts (%d unseen), want 2", len(rows), unseen)
	}
	var vanID, phoneID int64
	for _, a := range rows {
		if a.Device == "karim-van" {
			vanID = a.ID
		}
		if a.Device == "karim-phone" {
			phoneID = a.ID
		}
	}

	// A client is scoped to karim-phone only: the van's alert is not in their list, and
	// clearing it is answered as if it did not exist.
	client := login(t, h, "client")
	if rows, _ := listAlerts(t, h, "/api/alerts", client); len(rows) != 1 || rows[0].Device != "karim-phone" {
		t.Fatalf("client list = %+v, want the phone only", rows)
	}
	if rec := post(t, h, "/api/alerts/"+strconv.FormatInt(vanID, 10)+"/seen", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("client cleared another device's alert: %d %s", rec.Code, rec.Body.String())
	}
	// Mark all from that same scope leaves the van's alert alone.
	if rec := post(t, h, "/api/alerts/seen", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("mark all = %d %s", rec.Code, rec.Body.String())
	}
	rows, unseen = listAlerts(t, h, "/api/alerts", manager)
	if unseen != 1 {
		t.Fatalf("after the client cleared theirs, manager sees %d unseen, want 1 (the van)", unseen)
	}
	for _, a := range rows {
		if a.ID == phoneID && !a.Seen {
			t.Fatal("the client's own alert was not marked")
		}
		if a.ID == vanID && a.Seen {
			t.Fatal("mark all reached a device outside the client's scope")
		}
	}

	// An administrator acting on another company cannot touch these rows.
	admin := login(t, h, "admin")
	if rec := post(t, h, "/api/alerts/"+strconv.FormatInt(vanID, 10)+"/seen?company=other", admin, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("admin cleared an alert through another company: %d %s", rec.Code, rec.Body.String())
	}
	// The manager can.
	if rec := post(t, h, "/api/alerts/"+strconv.FormatInt(vanID, 10)+"/seen", manager, ""); rec.Code != http.StatusOK {
		t.Fatalf("manager clearing the van's alert = %d %s", rec.Code, rec.Body.String())
	}
}

func TestMarkingSeenNeedsACompanyAndAValidID(t *testing.T) {
	s, _ := alertServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")
	// An administrator with no company of their own must name one.
	if rec := post(t, h, "/api/alerts/seen", admin, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("mark all with no company = %d, want 400", rec.Code)
	}
	if rec := post(t, h, "/api/alerts/not-a-number/seen?company=karim", admin, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("mark seen with a bad id = %d, want 400", rec.Code)
	}
	if rec := post(t, h, "/api/alerts/999999/seen?company=karim", admin, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("mark seen on a missing alert = %d, want 404", rec.Code)
	}
}

package ingest

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/karim/tracker/internal/auth"
	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
)

// newPanelServer builds a service with a small fleet across two companies and one account per
// role, so every permission claim can be checked against a real request.
func newPanelServer(t *testing.T) (*Server, *store.Memory) {
	t.Helper()
	reg := protocol.NewRegistry()
	reg.Add(protocol.Device{IMEI: "111", ID: "karim-phone", Plate: "PHONE-1", Company: "karim", Group: "demo"})
	reg.Add(protocol.Device{IMEI: "222", ID: "karim-van", Plate: "VAN-2", Company: "karim", Group: "jeddah"})
	reg.Add(protocol.Device{IMEI: "333", ID: "other-truck", Plate: "TRK-3", Company: "other", Group: "demo"})

	mem := &store.Memory{}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 30.1, Lon: 31.1, Timestamp: now.Unix()}, protocol.Device{})
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-van", Lat: 30.2, Lon: 31.2, Timestamp: now.Unix()}, protocol.Device{})
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "other-truck", Lat: 30.3, Lon: 31.3, Timestamp: now.Unix()}, protocol.Device{})

	mk := func(id, name, role, company, group string, devices ...string) *auth.User {
		salt := "salt-" + id
		hash, err := auth.HashPassword("pw-"+id, salt, 1000)
		if err != nil {
			t.Fatalf("hash: %v", err)
		}
		return &auth.User{ID: id, Username: id, Name: name, Role: auth.Role(role),
			Company: company, Group: group, Devices: devices, Salt: salt, Hash: hash, Iterations: 1000}
	}
	users := []*auth.User{
		mk("admin", "مدير النظام", "admin", "", ""),
		mk("manager", "مدير الشركة", "manager", "karim", ""),
		mk("supervisor", "مشرف", "supervisor", "karim", "demo"),
		mk("dispatcher", "منسّق", "dispatcher", "karim", "demo"),
		mk("client", "عميل", "client", "karim", "", "karim-phone"),
		mk("viewer", "مشاهد", "viewer", "karim", "", "karim-phone"),
	}
	accounts := auth.NewMemory(users)
	// The fixture's companies are on the unlimited plan: these tests are about permissions and
	// scoping, and a plan limit firing in the middle of them would be a different test's noise.
	for _, c := range []string{"karim", "other"} {
		_ = accounts.SetSubscription(context.Background(), auth.Subscription{
			CompanyID: c, PlanID: "fleet", Status: "active",
		})
	}
	s := &Server{
		Reg:   reg,
		Store: mem,
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Token: "owner-token",
		Auth:  accounts,
		Now:   func() time.Time { return now },
	}
	return s, mem
}

func login(t *testing.T, h http.Handler, user string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": user, "password": "pw-" + user})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s = %d %s", user, rec.Code, rec.Body.String())
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Token == "" {
		t.Fatalf("login %s returned no token: %v", user, err)
	}
	return out.Token
}

func get(t *testing.T, h http.Handler, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	h.ServeHTTP(rec, req)
	return rec
}

// Every role logs in and sees exactly the devices its scope allows. The expected sets are
// written out, so a change in the permission model cannot slip through unnoticed.
func TestEachRoleSeesOnlyItsDevices(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	want := map[string][]string{
		"admin":      {"karim-phone", "karim-van", "other-truck"},
		"manager":    {"karim-phone", "karim-van"},
		"supervisor": {"karim-phone"},
		"dispatcher": {"karim-phone"},
		"client":     {"karim-phone"},
		"viewer":     {"karim-phone"},
	}
	for user, expected := range want {
		token := login(t, h, user)
		rec := get(t, h, "/api/my/devices", token)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", user, rec.Code)
		}
		var out struct {
			Devices []struct {
				ID string `json:"id"`
			} `json:"devices"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: json: %v", user, err)
		}
		got := make([]string, 0, len(out.Devices))
		for _, d := range out.Devices {
			got = append(got, d.ID)
		}
		if len(got) != len(expected) {
			t.Fatalf("%s sees %v, want %v", user, got, expected)
		}
		for i := range expected {
			if !contains(got, expected[i]) {
				t.Fatalf("%s sees %v, want %v", user, got, expected)
			}
		}
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// A device outside your scope is answered as if it did not exist: a 403 would confirm the id
// belongs to somebody else.
func TestOutOfScopeDeviceIsNotFound(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()

	client := login(t, h, "client")
	if rec := get(t, h, "/api/positions/latest?device=karim-phone", client); rec.Code != http.StatusOK {
		t.Fatalf("client own device = %d", rec.Code)
	}
	if rec := get(t, h, "/api/positions/latest?device=other-truck", client); rec.Code != http.StatusNotFound {
		t.Fatalf("client foreign device = %d, want 404", rec.Code)
	}
	if rec := get(t, h, "/api/trips?device=other-truck", client); rec.Code != http.StatusNotFound {
		t.Fatalf("client foreign trips = %d, want 404", rec.Code)
	}
	if rec := get(t, h, "/api/trips?device=karim-phone", client); rec.Code != http.StatusOK {
		t.Fatalf("client own trips = %d", rec.Code)
	}

	// Without a device filter the list itself must be filtered, not just the lookup.
	rec := get(t, h, "/api/positions/latest", client)
	if rec.Code != http.StatusOK {
		t.Fatalf("client list = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "other-truck") || strings.Contains(rec.Body.String(), "karim-van") {
		t.Fatalf("client's position list leaked another device: %s", rec.Body.String())
	}
}

func TestAnonymousIsRefusedEverywhere(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	for _, path := range []string{"/api/me", "/api/my/devices", "/api/positions/latest", "/api/trips"} {
		if rec := get(t, h, path, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a session = %d, want 401", path, rec.Code)
		}
	}
}

// The owner link on the map must keep working exactly as before: it sees the whole fleet.
func TestOwnerTokenStillSeesEverything(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	rec := get(t, h, "/api/positions/latest?device=other-truck", "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner token = %d, want 200", rec.Code)
	}
}

func TestLoginRefusalsAreIndistinguishable(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	post := func(body map[string]string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		return rec
	}
	wrongPassword := post(map[string]string{"username": "client", "password": "nope"})
	unknownUser := post(map[string]string{"username": "ghost", "password": "nope"})
	if wrongPassword.Code != http.StatusUnauthorized || unknownUser.Code != http.StatusUnauthorized {
		t.Fatalf("refusals = %d / %d, want 401 both", wrongPassword.Code, unknownUser.Code)
	}
	if wrongPassword.Body.String() != unknownUser.Body.String() {
		t.Fatalf("the two refusals differ, which tells an attacker which usernames exist: %q vs %q",
			wrongPassword.Body.String(), unknownUser.Body.String())
	}
}

func TestLogoutEndsTheSession(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	token := login(t, h, "manager")
	if rec := get(t, h, "/api/me", token); rec.Code != http.StatusOK {
		t.Fatalf("me before logout = %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout = %d", rec.Code)
	}
	if rec := get(t, h, "/api/me", token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout = %d, want 401", rec.Code)
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	last := 0
	for i := 0; i < 12; i++ {
		b, _ := json.Marshal(map[string]string{"username": "client", "password": "wrong"})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("the twelfth attempt = %d, want 429", last)
	}
}

// The panel page itself carries no secrets: it is a shell that asks the API for everything.
func TestPanelPageIsAShellWithNoSecrets(t *testing.T) {
	s, _ := newPanelServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panel", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("panel = %d", rec.Code)
	}
	page := rec.Body.String()
	for _, want := range []string{
		"لوحة المتابعة", "/api/login", "/api/my/devices", "sessionStorage",
		"white-space:nowrap",       // the status chip cannot break into two words
		"@media (max-width:520px)", // and the row re-lays out on a phone
		"آخر ظهور",                 // every row says when the device was last heard from
		"لم يرسل أي موقع بعد",      // and says so plainly when it never has
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("panel is missing %q", want)
		}
	}
	if strings.Contains(page, "owner-token") || strings.Contains(page, "pw-") {
		t.Fatal("the panel page carries a credential")
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %q, want SAMEORIGIN: our own preview frames it, nobody else may", got)
	}
}

// A device registered by IMEI alone (the GT06 fleet) must still appear and still be scoped:
// otherwise a whole company of trackers is invisible in the panel.
func TestImeiOnlyDevicesAreListedAndScoped(t *testing.T) {
	s, _ := newPanelServer(t)
	s.Reg.Add(protocol.Device{IMEI: "869999000000101", Plate: "TRK-9", Company: "karim", Group: "demo"})
	h := s.Handler()

	admin := login(t, h, "admin")
	rec := get(t, h, "/api/my/devices", admin)
	if !strings.Contains(rec.Body.String(), "869999000000101") {
		t.Fatalf("an IMEI-only device is missing from the admin list: %s", rec.Body.String())
	}
	client := login(t, h, "client")
	rec = get(t, h, "/api/my/devices", client)
	if strings.Contains(rec.Body.String(), "869999000000101") {
		t.Fatal("a client saw an IMEI-only device that was not assigned to them")
	}
}

// A synthetic device must be marked as such wherever a person reads it, not only in a config
// file: the panel row, the device status the map reads, and the map's own panel.
func TestDemoDevicesAreMarkedEverywhereTheyAppear(t *testing.T) {
	s, _ := newPanelServer(t)
	s.Reg.Add(protocol.Device{IMEI: "869999000000101", Plate: "TRK-1", Company: "demo", Group: "dammam", Demo: true})
	h := s.Handler()

	admin := login(t, h, "admin")
	rec := get(t, h, "/api/my/devices", admin)
	var out struct {
		Devices []struct {
			ID   string `json:"id"`
			Demo bool   `json:"demo"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	seenDemo, seenReal := false, false
	for _, d := range out.Devices {
		if d.ID == "869999000000101" {
			seenDemo = d.Demo
		}
		if d.ID == "karim-phone" && d.Demo {
			seenReal = true
		}
	}
	if !seenDemo {
		t.Fatal("the demo device is not flagged demo in the device list")
	}
	if seenReal {
		t.Fatal("a real device was flagged demo")
	}

	// The status endpoint the map reads carries the same flag.
	rec = get(t, h, "/api/devices/status", "owner-token")
	if !strings.Contains(rec.Body.String(), `"demo":true`) {
		t.Fatalf("device status does not mark the demo device: %s", rec.Body.String())
	}

	// And both pages say it in words.
	for _, path := range []string{"/panel", "/map?token=owner-token"} {
		rec := get(t, h, path, "")
		if !strings.Contains(rec.Body.String(), "بيانات تجريبية") && !strings.Contains(rec.Body.String(), "تجريبي") {
			t.Fatalf("%s does not mark demo data", path)
		}
	}
}

// The product is one app, not a handful of links. /app is the address a person is given, and
// every screen is a view inside it: the map included, which used to be a separate page he had
// to be handed with a token.
func TestAppIsOneEntryWithEveryViewInsideIt(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()

	for _, path := range []string{"/app", "/panel"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d, want 200: the app is served without a token, the session is the auth", path, rec.Code)
		}
		page := rec.Body.String()
		for _, want := range []string{
			"لوحة المعلومات", "الأجهزة", "الرحلات", "الخريطة", "التقارير", "التنبيهات",
			"/api/my/devices", "/api/trips", "/api/me", "/api/login",
			"/map?embed=1", // the map is a view here, not a second link
		} {
			if !strings.Contains(page, want) {
				t.Fatalf("%s is missing %q", path, want)
			}
		}
	}
}

// The map page is reachable two ways and no third: a signed-in session for the view inside the
// app, or the API token for a link handed to someone outside it. Without either, no page.
func TestMapPageTakesASessionInsteadOfAToken(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?embed=1&device=karim-phone", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous map = %d, want 401", rec.Code)
	}

	session := login(t, h, "manager")
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/map?embed=1&device=karim-phone", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: session})
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("map with a session = %d, want 200 without any token in the URL", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `id="map"`) {
		t.Fatal("the map page served to a session is not the map page")
	}
	// Inside the app the map does not offer a link back to the app it is already in.
	if !strings.Contains(rec.Body.String(), `params.get("embed")`) {
		t.Fatal("the map page does not distinguish the embedded view")
	}
	// And it must not demand a token it was never given: embedded, the cookie is the auth.
	if !strings.Contains(rec.Body.String(), "!token && !EMBEDDED") {
		t.Fatal("the map page still refuses to read without a token even inside a session")
	}
}

// The map view inside the app reads device status with the session cookie, so this endpoint
// must accept one - and must keep the scope rule while doing it, rather than becoming a door
// around it.
func TestDeviceStatusTakesASessionAndKeepsTheScope(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/devices/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401", rec.Code)
	}

	session := login(t, h, "client")
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/devices/status", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: session})
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status with a session = %d, want 200", rec.Code)
	}
	var out struct {
		Devices []struct {
			Device string `json:"device"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Devices) != 1 || out.Devices[0].Device != "karim-phone" {
		t.Fatalf("a client sees %+v, want only karim-phone", out.Devices)
	}
}

// The app ships both themes as designed surfaces, remembers the choice, and stops moving for
// anyone who asked the system to reduce motion.
func TestAppHasBothThemesAndRespectsReducedMotion(t *testing.T) {
	s, _ := newPanelServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app", nil))
	page := rec.Body.String()
	for _, want := range []string{
		`data-theme="light"`, `[data-theme="dark"]`, "localStorage.setItem(THEME_KEY",
		"prefers-color-scheme", "prefers-reduced-motion", "toggleTheme",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("the app is missing %q", want)
		}
	}
}

// While the database that holds the accounts is still waking up, a login must say so rather
// than answer "wrong password": the second answer is a false statement about a real person.
func TestLoginSaysServiceWakingWhileTheAccountStoreIsEmpty(t *testing.T) {
	s, _ := newPanelServer(t)
	s.Auth = auth.NewLazy()
	h := s.Handler()
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "pw-admin"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After header")
	}
	if !strings.Contains(rec.Body.String(), "تستيقظ") {
		t.Fatalf("the message does not say the service is waking: %s", rec.Body.String())
	}
}

// The administration screen used to be a card that said it was not built. A placeholder that
// outlives the feature is worse than no screen: it teaches people not to trust the panel.
func TestPanelHasARealAdminScreen(t *testing.T) {
	page := string(panelHTML)
	for _, want := range []string{`id="view-admin"`, `id="userForm"`, `id="usersTable"`,
		`id="devTable"`, `id="companyForm"`, `id="fRole"`, `id="fCompany"`,
		`id="billingRows"`, `id="invoiceTable"`, `id="planForm"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("the admin screen is missing %s", want)
		}
	}
	if strings.Contains(page, "شاشات الإدارة نفسها لم تُبنَ بعد") {
		t.Fatal("the old placeholder text is still in the page")
	}
	// The reports screen is real too: a device picker, a period and a CSV export.
	for _, want := range []string{`id="view-reports"`, `id="repTable"`, `id="repDevice"`, `id="repCsv"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("the reports screen is missing %s", want)
		}
	}
	// Report clock times are the fleet's, not the reader's browser clock.
	if !strings.Contains(page, "function fleetClock(") || !strings.Contains(page, "timeZone: tz") {
		t.Fatal("the report does not format its clock times in the fleet timezone")
	}
	// A cleared message hides its box; an empty bordered strip under the toolbar reads as a bug.
	if !strings.Contains(page, "show(el, !!(text || kind));") {
		t.Fatal("clearing a form message leaves an empty box on the page")
	}
	// On a phone the report hides its two clock columns instead of clipping them mid-word.
	if !strings.Contains(page, "#repTable th:nth-child(5)") {
		t.Fatal("the report table has no narrow-screen rule for its clock columns")
	}
	if strings.Contains(page, "لا يوجد تقرير جاهز بعد") {
		t.Fatal("the reports placeholder is still in the page")
	}
	// Native date inputs render the browser's own locale, which puts mm/dd/yyyy in an Arabic
	// screen. The product asks for a date in one written format instead.
	if strings.Contains(page, `type="date"`) {
		t.Fatal("a native date input is back: it shows the browser locale, not Arabic")
	}
}

// A browser that signed in through the form keeps the token in sessionStorage as well as the
// cookie. If a stale token is tried first and the cookie is never consulted, the panel shows the
// login screen to someone who is signed in - the exact confusion the state rules forbid.
func TestStaleBearerTokenDoesNotHideAGoodCookie(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()
	session := login(t, h, "admin")

	req := httptest.NewRequest(http.MethodGet, "/api/admin/data", nil)
	req.Header.Set("Authorization", "Bearer stale-token-from-an-older-login")
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: session})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("a stale token shadowed a valid session: %d %s", rec.Code, rec.Body.String())
	}
}

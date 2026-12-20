package ingest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/karim/tracker/internal/protocol"
)

// The panel is where the user reads accuracy, battery and the offline state, so the page
// itself is the thing under test: the three rows must exist, and the offline threshold must
// come from the server's published rule rather than a private copy that drifts.
func TestMapPanelShowsAccuracyBatteryAndLastSeen(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	page := rec.Body.String()

	for _, id := range []string{`id="acc"`, `id="batt"`, `id="seen"`, `id="online"`} {
		if !strings.Contains(page, id) {
			t.Fatalf("panel is missing the %s row", id)
		}
	}
	// The rule is read from the API that enforces it.
	if !strings.Contains(page, "/api/devices/status") {
		t.Fatal("panel does not ask the server for device status")
	}
	if !strings.Contains(page, "offline_after_seconds") {
		t.Fatal("panel does not use the server's offline threshold")
	}
	// A device that sends no accuracy or battery must not be shown as zero.
	if strings.Count(page, "لم يرسلها الجهاز") < 2 {
		t.Fatal("panel does not distinguish a missing value from zero")
	}
	// The old private copy of the rule must be gone.
	if strings.Contains(page, "age > 300") {
		t.Fatal("panel still carries its own hardcoded offline threshold")
	}
}

// A bundled tile set only covers the city it was cut from, so the page must point at global
// sources and must say something when they fail instead of leaving a blank dark canvas.
func TestMapPanelUsesGlobalBasemapsAndExplainsFailure(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	page := rec.Body.String()

	for _, want := range []string{
		"tile.openstreetmap.org",  // primary: global raster
		"server.arcgisonline.com", // fallback: global imagery
		`id="basemap"`,            // where the failure is said out loud
		"cdn.jsdelivr.net",        // second CDN for the map library
		"#e8e6e1",                 // light canvas, not the dark page colour
		"تعذّر تحميل خريطة الأساس", // the sentence when no basemap works
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("panel is missing %q", want)
		}
	}
}

// Live readings must never be served from a cache: a stale last-seen tells the operator a
// silent device is online, and a stale position puts a truck where it no longer is.
func TestAPIResponsesAreNotCacheable(t *testing.T) {
	s, mem := newTestServer(t)
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 30.76, Lon: 31.34}, protocol.Device{})
	for _, path := range []string{"/api/devices/status", "/api/positions/latest", "/api/trips"} {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?token=secret-token", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("%s Cache-Control = %q, want no-store", path, cc)
		}
	}
}

// The coordinates are labelled, because a bare "lat, lon" pair reads backwards in an RTL
// layout and someone can read the position out to a customer in the wrong order.
func TestMapPanelLabelsCoordinates(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	page := rec.Body.String()
	for _, want := range []string{"خط العرض", "خط الطول"} {
		if !strings.Contains(page, want) {
			t.Fatalf("panel does not label coordinates with %q", want)
		}
	}
}

// The map must load its tiles from our own origin first: a network that cannot reach the
// public tile hosts can still reach us, and only a server-side fetch fixes that.
func TestMapPanelLoadsTilesFromOurOwnOrigin(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	page := rec.Body.String()
	if !strings.Contains(page, `"/tiles/{z}/{x}/{y}.png"`) {
		t.Fatal("the map does not point at our own tile endpoint")
	}
	if !strings.Contains(page, "Imagery © Esri") {
		t.Fatal("the proxied tiles carry no attribution")
	}
}

// On a phone the panel must not cover the map it describes, and a missing distance must say
// what it means instead of showing a bare dash.
func TestMapPanelHasMobileSheetAndHonestEmptyState(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	page := rec.Body.String()
	for _, want := range []string{
		`id="sheetBar"`,            // the compact bar that opens the sheet
		`id="panelBody"`,           // the rows that stay collapsed on a phone
		"@media (max-width:640px)", // the narrow-screen rules
		"max-height:50vh",          // never more than half the screen
		"لا يوجد مقطع مقيس بعد",    // an honest empty state, not a dash
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("panel is missing %q", want)
		}
	}
}

// The page has to give him a way forward when the API is asleep: a visible control, the stage
// it is at, and an honest give-up. It must also fire by itself on the first failed load.
func TestMapPageHasWakeControl(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	page := rec.Body.String()
	for _, want := range []string{
		`id="wakeBtn"`,               // the visible control
		"بحاول أصحّي السيرفر",        // what it says while trying
		"السيرفر صحي، بجيب البيانات", // what it says when the health check passes
		"مقدرتش أصحّي السيرفر",       // and when it gives up
		"WAKE_BUDGET_MS",             // a bounded attempt, not an endless spinner
		"autoWoke",                   // fires by itself on the first failure
		"/healthz",                   // it pings the health endpoint, which needs no token
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("page is missing %q", want)
		}
	}
}

// The link to this page carries a credential for real location history. It must not be
// echoed into the page, must not be sendable to another host, must not travel in a URL the
// API sees, and the page must ask for no referrer and no preview.
func TestMapPageKeepsTheTokenOutOfUrlsAndPreviews(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	page := rec.Body.String()

	if strings.Contains(page, "secret-token") {
		t.Fatal("the page echoes the read token into the HTML")
	}
	for _, want := range []string{
		`name="referrer" content="no-referrer"`, // no Referer to unpkg or any tile host
		"noindex",                               // no search index, no archive
		"history.replaceState",                  // the token leaves the address bar
		"sessionStorage",                        // a reload still works after cleaning it
		`Authorization: "Bearer "`,              // the token travels in a header, not a URL
		`location.hash`,                         // the fragment is the preferred carrier
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("page is missing %q", want)
		}
	}
	for _, forbidden := range []string{`property="og:`, `name="twitter:`, `params.get("api")`} {
		if strings.Contains(page, forbidden) {
			t.Fatalf("page contains %q, which can leak or redirect the credential", forbidden)
		}
	}
}

// The header is the only place the token should need to be, so it must be enough on its own.
func TestBearerTokenWorksForReads(t *testing.T) {
	s, mem := newTestServer(t)
	_ = mem.SavePosition(t.Context(), protocol.Position{DeviceID: "karim-phone", Lat: 30.76, Lon: 31.34}, protocol.Device{})

	req := httptest.NewRequest(http.MethodGet, "/api/positions/latest", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer read = %d, want 200", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/positions/latest", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong bearer = %d, want 401", rec.Code)
	}
}

// The map page must not name a real device of its own accord. It used to fall back to one
// specific phone, which put that vehicle's name in front of anyone who could open the page,
// including the guest account that is scoped away from every real device.
func TestMapPageDoesNotDefaultToARealDevice(t *testing.T) {
	s, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/map?token=secret-token", nil))
	body := rec.Body.String()
	if strings.Contains(body, "karim-phone") {
		t.Fatal("the map page names a real device when opened without one")
	}
	if !strings.Contains(body, "افتح الخريطة من اللوحة") {
		t.Fatal("the map page has no empty state for a link that carries no device")
	}
}

// A session that is not allowed to see a device must not be able to open the map for it: the
// page used to render and then name the vehicle in its empty state, which is a real device's
// name handed to an account scoped away from it.
func TestMapPageRefusesADeviceOutsideTheSessionScope(t *testing.T) {
	s, _ := newPanelServer(t)
	h := s.Handler()

	// The client account in the fixture may see karim-phone and nothing else.
	session := login(t, h, "client")
	req := httptest.NewRequest(http.MethodGet, "/map?device=karim-van", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: session})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("out-of-scope map page status = %d, want 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "karim-van") {
		t.Fatal("the refusal names the device it refused")
	}

	// The device the account does hold still opens.
	req = httptest.NewRequest(http.MethodGet, "/map?device=karim-phone", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: session})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("in-scope map page status = %d, want 200", rec.Code)
	}

	// The owner's token is not scoped: it still opens any device.
	req = httptest.NewRequest(http.MethodGet, "/map?device=karim-van&token=owner-token", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner token map page status = %d, want 200", rec.Code)
	}
}

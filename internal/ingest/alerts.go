package ingest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/karim/tracker/internal/alert"
	"github.com/karim/tracker/internal/auth"
	"github.com/karim/tracker/internal/geo"
	"github.com/karim/tracker/internal/protocol"
)

// Zones and alerts over HTTP.
//
// Two rules shape this file. A zone belongs to a company, and the company comes from the
// session, never from the request body: a person cannot draw a zone into someone else's fleet.
// And the evaluation happens where the position arrives, so an alert exists the moment the
// sample that caused it was stored - not when someone happens to open a screen.

// zoneCacheSeconds is how long a company's zones are reused before the database is asked again.
// Every position from every vehicle would otherwise be a query, and a zone changes rarely.
const zoneCacheSeconds = 30

type cachedZones struct {
	zones []geo.Zone
	at    time.Time
}

// ObservePosition evaluates one position against the company's zones and writes what it caused.
// It is exported for the demo writer, which feeds positions the same way a report does and has
// to reach the same rule; the alternative was a second copy of the evaluation in package main.
func (s *Server) ObservePosition(ctx context.Context, d protocol.Device, p protocol.Position) {
	s.observeDevice(ctx, d, p)
}

// observeDevice evaluates one stored position against the company's zones and writes whatever
// alert came out of it. It never fails a request: a position that was stored is stored, and a
// problem with the zones is logged rather than turned into a device error.
func (s *Server) observeDevice(ctx context.Context, d protocol.Device, p protocol.Position) {
	if s.Zones == nil || s.Engine == nil || d.Company == "" {
		return
	}
	zones := s.companyZones(ctx, d.Company)
	if len(zones) == 0 {
		return
	}
	created := s.Engine.Observe(d.Key(), geo.Point{Lat: p.Lat, Lon: p.Lon}, zones)
	if len(created) == 0 {
		return
	}
	for _, a := range created {
		a.Company = d.Company
		if err := s.Zones.SaveAlert(ctx, a); err != nil {
			s.Log.Error("alert save failed", "err", err, "device", d.Plate, "zone", a.ZoneName)
			continue
		}
		s.Log.Info("alert", "device", d.Plate, "kind", a.Kind, "zone", a.ZoneName)
	}
}

func (s *Server) companyZones(ctx context.Context, company string) []geo.Zone {
	s.zoneMu.Lock()
	if c, ok := s.zoneCache[company]; ok && s.Now().Sub(c.at) < zoneCacheSeconds*time.Second {
		zones := c.zones
		s.zoneMu.Unlock()
		return zones
	}
	s.zoneMu.Unlock()

	zones, err := s.Zones.Zones(ctx, company)
	if err != nil {
		s.Log.Error("zones read failed", "err", err, "company", company)
		return nil
	}
	s.zoneMu.Lock()
	if s.zoneCache == nil {
		s.zoneCache = map[string]cachedZones{}
	}
	s.zoneCache[company] = cachedZones{zones: zones, at: s.Now()}
	s.zoneMu.Unlock()
	return zones
}

// forgetZones drops a company's cached zones after a change, so a zone the person just drew is
// used by the next position instead of up to 30 seconds later.
func (s *Server) forgetZones(company string) {
	s.zoneMu.Lock()
	delete(s.zoneCache, company)
	s.zoneMu.Unlock()
}

// callerCompany is the company a request acts on: the session's own, or for an administrator
// who belongs to none, the one named explicitly. An administrator with no company and no name
// gets nothing rather than everything.
func callerCompany(u *auth.User, r *http.Request) string {
	if u.Company != "" {
		return u.Company
	}
	return strings.TrimSpace(r.URL.Query().Get("company"))
}

func newZoneID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "z-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return "z-" + hex.EncodeToString(b[:])
}

func (s *Server) zonesStore() (alert.Store, bool) {
	if s.Zones == nil || !s.storageReady() {
		return nil, false
	}
	// A holder that is not filled yet answers "not ready" rather than an empty list, so a
	// screen never shows "no zones" for a database that is still connecting.
	if lz, ok := s.Zones.(interface{ Ready() bool }); ok && !lz.Ready() {
		return nil, false
	}
	return s.Zones, true
}

func (s *Server) listZones(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	if !u.Can(auth.CapPositions) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية عرض المناطق"})
		return
	}
	store, ok := s.zonesStore()
	if !ok {
		s.notReady(w)
		return
	}
	company := callerCompany(u, r)
	if company == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "حدّد الشركة"})
		return
	}
	zones, err := store.Zones(r.Context(), company)
	if err != nil {
		s.Log.Error("zones", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة المناطق"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"zones": zones})
}

type zoneBody struct {
	Name    string      `json:"name"`
	Kind    string      `json:"kind"`
	Lat     float64     `json:"lat"`
	Lon     float64     `json:"lon"`
	RadiusM float64     `json:"radius_m"`
	Ring    []geo.Point `json:"ring"`
}

// validateZone is the one place that decides what a drawable zone is, so the screen and the
// engine cannot disagree about it.
func validateZone(b zoneBody) (geo.Zone, string) {
	name := strings.TrimSpace(b.Name)
	if name == "" {
		return geo.Zone{}, "اكتب اسمًا للمنطقة"
	}
	if len([]rune(name)) > 60 {
		return geo.Zone{}, "اسم المنطقة طويل، ٦٠ حرفًا كحد أقصى"
	}
	switch b.Kind {
	case "circle":
		if b.RadiusM < 50 || b.RadiusM > 50000 {
			return geo.Zone{}, "نصف القطر يجب أن يكون بين ٥٠ و٥٠٠٠٠ متر"
		}
		if !validPoint(b.Lat, b.Lon) {
			return geo.Zone{}, "إحداثيات المركز غير صالحة"
		}
		return geo.Zone{Name: name, Kind: "circle", Center: geo.Point{Lat: b.Lat, Lon: b.Lon}, Radius: b.RadiusM}, ""
	case "polygon":
		if len(b.Ring) < 3 {
			return geo.Zone{}, "المضلّع يحتاج ثلاث نقاط على الأقل"
		}
		if len(b.Ring) > 200 {
			return geo.Zone{}, "المضلّع طويل، ٢٠٠ نقطة كحد أقصى"
		}
		for _, p := range b.Ring {
			if !validPoint(p.Lat, p.Lon) {
				return geo.Zone{}, "في المضلّع نقطة بإحداثيات غير صالحة"
			}
		}
		return geo.Zone{Name: name, Kind: "polygon", Ring: b.Ring}, ""
	}
	return geo.Zone{}, "نوع المنطقة يجب أن يكون دائرة أو مضلّعًا"
}

func validPoint(lat, lon float64) bool {
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 && !(lat == 0 && lon == 0)
}

func (s *Server) createZone(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	if !u.Can(auth.CapDevices) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية رسم المناطق"})
		return
	}
	store, ok := s.zonesStore()
	if !ok {
		s.notReady(w)
		return
	}
	var body zoneBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "طلب غير صالح"})
		return
	}
	z, problem := validateZone(body)
	if problem != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": problem})
		return
	}
	company := callerCompany(u, r)
	if company == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "حدّد الشركة"})
		return
	}
	z.ID = newZoneID()
	if err := store.CreateZone(r.Context(), company, u.ID, z); err != nil {
		s.Log.Error("create zone", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر حفظ المنطقة"})
		return
	}
	s.forgetZones(company)
	writeJSON(w, http.StatusCreated, map[string]any{"zone": z})
}

func (s *Server) deleteZone(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	if !u.Can(auth.CapDevices) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية حذف المناطق"})
		return
	}
	store, ok := s.zonesStore()
	if !ok {
		s.notReady(w)
		return
	}
	company := callerCompany(u, r)
	if company == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "حدّد الشركة"})
		return
	}
	id := r.PathValue("id")
	if err := store.DeleteZone(r.Context(), company, id); err != nil {
		// The same answer for "no such zone" and "not yours".
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "منطقة غير موجودة"})
		return
	}
	s.forgetZones(company)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	if !u.Can(auth.CapPositions) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية عرض التنبيهات"})
		return
	}
	store, ok := s.zonesStore()
	if !ok {
		s.notReady(w)
		return
	}
	company := callerCompany(u, r)
	if company == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "حدّد الشركة"})
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	list, err := store.Alerts(r.Context(), company, limit)
	if err != nil {
		s.Log.Error("alerts", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة التنبيهات"})
		return
	}
	// An alert about a device the caller cannot see is not theirs to read, even inside their
	// own company: the same scope rule the rest of the panel follows. The plate travels with
	// the row so the screen can name the vehicle without a second request per line.
	visible := make([]alert.Alert, 0, len(list))
	for _, a := range list {
		d, ok := s.Reg.Get(a.Device)
		if !ok || !visibleDevice(u, d) {
			continue
		}
		a.Plate = d.Plate
		visible = append(visible, a)
	}
	unseen := 0
	for _, a := range visible {
		if !a.Seen {
			unseen++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": visible, "unseen": unseen})
}

// visibleDevices is the set of device keys this caller may see, in the shape the alert store
// takes. It is what keeps "mark as seen" inside the scope the list already obeys: the store
// refuses an alert about a device that is not in this set.
func (s *Server) visibleDevices(u *auth.User) []string {
	out := make([]string, 0, 8)
	for _, d := range s.Reg.All() {
		if k := d.Key(); k != "" && visibleDevice(u, d) {
			out = append(out, k)
		}
	}
	return out
}

// markAlertSeen records that one alert has been read. It is the company's answer, not one
// person's: the schema carries a single flag per alert.
func (s *Server) markAlertSeen(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	if !u.Can(auth.CapPositions) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية تعديل التنبيهات"})
		return
	}
	store, ok := s.zonesStore()
	if !ok {
		s.notReady(w)
		return
	}
	company := callerCompany(u, r)
	if company == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "حدّد الشركة"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "تنبيه غير صالح"})
		return
	}
	found, err := store.MarkSeen(r.Context(), company, id, s.visibleDevices(u))
	if err != nil {
		s.Log.Error("mark alert seen", "err", err, "id", id)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر تحديث التنبيه"})
		return
	}
	if !found {
		// The same answer for "no such alert" and "not yours".
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "تنبيه غير موجود"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "seen": true})
}

// markAllAlertsSeen clears the unseen list for the devices this caller may see, and reports
// how many rows actually changed, so the screen can say what it did instead of assuming.
func (s *Server) markAllAlertsSeen(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	if !u.Can(auth.CapPositions) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية تعديل التنبيهات"})
		return
	}
	store, ok := s.zonesStore()
	if !ok {
		s.notReady(w)
		return
	}
	company := callerCompany(u, r)
	if company == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "حدّد الشركة"})
		return
	}
	n, err := store.MarkAllSeen(r.Context(), company, s.visibleDevices(u))
	if err != nil {
		s.Log.Error("mark all alerts seen", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر تحديث التنبيهات"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": n})
}

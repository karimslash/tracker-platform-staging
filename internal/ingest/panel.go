package ingest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/karim/tracker/internal/auth"
	"github.com/karim/tracker/internal/protocol"
)

// SessionCookie is the cookie a signed-in browser carries. The panel page uses it so a reload
// keeps the session; API clients use the Authorization header instead.
const SessionCookie = "tracker_session"

// sessionTTL is how long a login lasts. Twelve hours: a shift, not a month.
const sessionTTL = 12 * time.Hour

// ownerUser is who the API token represents. The map link is the owner's own view of the
// whole fleet, so it keeps working exactly as before and sees everything.
func ownerUser() *auth.User {
	return &auth.User{ID: "owner", Username: "owner", Name: "رابط المالك", Role: auth.RoleAdmin}
}

// caller resolves who is asking: the API token means the owner, a session token means a
// person. A request with neither is anonymous.
func (s *Server) caller(r *http.Request) (*auth.User, string) {
	if s.authorized(r) {
		return ownerUser(), ""
	}
	if s.Auth == nil {
		return nil, ""
	}
	// A browser can carry two credentials at once: a session cookie, and a token left in
	// sessionStorage by an earlier login. Preferring the header alone meant a stale token hid a
	// perfectly good session and the panel showed the login screen to someone who had just
	// signed in. Both are tried, and the one that resolves wins.
	header := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		header = strings.TrimPrefix(h, "Bearer ")
	}
	cookie := ""
	if c, err := r.Cookie(SessionCookie); err == nil {
		cookie = c.Value
	}
	for _, token := range []string{header, cookie} {
		if token == "" {
			continue
		}
		if u, err := s.Auth.SessionUser(token); err == nil {
			return u, token
		}
	}
	return nil, ""
}

// sessionUser resolves a signed-in browser from the session cookie alone. It exists so a
// page can be reached from inside the app without a token in its URL.
func (s *Server) sessionUser(r *http.Request) *auth.User {
	if s.Auth == nil {
		return nil
	}
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	u, err := s.Auth.SessionUser(c.Value)
	if err != nil {
		return nil
	}
	return u
}

// scopeOf turns a device into the slice of the fleet it belongs to.
func scopeOf(d protocol.Device) auth.DeviceScope {
	return auth.DeviceScope{Company: d.Company, Group: d.Group}
}

// visibleDevice reports whether the caller may see this device at all.
func visibleDevice(u *auth.User, d protocol.Device) bool {
	return u.Allows(scopeOf(d), d.Key())
}

// writeAuth writes the one refusal the panel endpoints share.
func writeAuth(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "تحتاج تسجيل الدخول"})
}

// login exchanges a username and password for a session token.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تسجيل الدخول غير مهيأ"})
		return
	}
	if !s.allow("login:"+clientIP(r), 10, s.Now()) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "محاولات كثيرة، انتظر دقيقة"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "طلب غير صالح"})
		return
	}
	u, err := s.Auth.UserByUsername(body.Username)
	// The database that holds the accounts may still be waking up. Saying "wrong password"
	// then would be a lie about the person's own account, so this case has its own answer.
	if errors.Is(err, auth.ErrNotReady) {
		w.Header().Set("Retry-After", "3")
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "الخدمة تستيقظ، انتظر ثانية وأعد المحاولة"})
		return
	}
	// One answer for a wrong user and a wrong password: a different message would tell an
	// attacker which usernames exist.
	if err != nil || !auth.CheckPassword(u, body.Password) {
		s.Log.Warn("login failed", "user", body.Username, "ip", clientIP(r))
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "اسم المستخدم أو كلمة المرور غير صحيحة"})
		return
	}
	sess, err := s.Auth.CreateSession(u.ID, sessionTTL)
	if err != nil {
		s.Log.Error("session create", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "تعذّر إنشاء الجلسة"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: sess.Token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: true, Expires: sess.Expires,
	})
	s.Log.Info("login", "user", u.Username, "role", string(u.Role), "ip", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"token": sess.Token,
		"user":  userView(u),
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	_, token := s.caller(r)
	if token != "" && s.Auth != nil {
		_ = s.Auth.DeleteSession(token)
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": userView(u)})
}

// userView is what the browser is allowed to know about the signed-in person.
func userView(u *auth.User) map[string]any {
	caps := make([]string, 0, 6)
	for _, c := range u.Capabilities() {
		caps = append(caps, string(c))
	}
	return map[string]any{
		"id":           u.ID,
		"name":         u.Name,
		"username":     u.Username,
		"role":         string(u.Role),
		"company":      u.Company,
		"group":        u.Group,
		"devices":      u.Devices,
		"capabilities": caps,
	}
}

// myDevices lists only the devices this caller may see, with the last time each was heard
// from. It is the panel's home screen and the honest answer to "what am I allowed to watch".
func (s *Server) myDevices(w http.ResponseWriter, r *http.Request) {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return
	}
	if !u.Can(auth.CapPositions) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية عرض المواقع"})
		return
	}
	lastSeen := map[string]time.Time{}
	if s.Store != nil {
		lastSeen = s.Store.LastSeen()
	}
	type row struct {
		ID        string `json:"id"`
		Plate     string `json:"plate"`
		Model     string `json:"model"`
		Company   string `json:"company"`
		Group     string `json:"group"`
		Online    bool   `json:"online"`
		Demo      bool   `json:"demo"`
		LastSeen  string `json:"last_seen,omitempty"`
		AgeSecond int64  `json:"age_seconds"`
	}
	now := s.Now()
	out := make([]row, 0, 8)
	for _, d := range s.Reg.All() {
		// A device registered by IMEI only (the GT06 fleet) has no id of its own; it is shown
		// and scoped by its IMEI, which is the identifier it actually reports under.
		id := d.Key()
		if id == "" || !u.Allows(scopeOf(d), id) {
			continue
		}
		r := row{ID: id, Plate: d.Plate, Model: d.Model, Company: d.Company, Group: d.Group,
			Demo: d.Demo, AgeSecond: -1}
		if t, ok := lastSeen[id]; ok && !t.IsZero() {
			r.LastSeen = t.UTC().Format(time.RFC3339)
			r.AgeSecond = int64(now.Sub(t).Seconds())
			r.Online = now.Sub(t) <= s.OfflineAfter
		}
		out = append(out, r)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out, "offline_after_seconds": int64(s.OfflineAfter.Seconds())})
}

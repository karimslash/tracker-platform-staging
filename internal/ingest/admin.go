package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/karim/tracker/internal/auth"
	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
)

// The administration screen's API. Three rules hold everywhere in this file:
//
//   - the actor must hold the capability for the kind of thing being changed, not merely be
//     signed in;
//   - the actor must be allowed to touch the company the change lands in, which for a manager
//     means its own company and nothing else;
//   - a refusal never reveals what the actor is not allowed to see.

// DeviceAdmin is the slice of the device store this screen needs. It is an interface so the
// handler tests can run without a database, and so the handler cannot reach for a query.
type DeviceAdmin interface {
	Devices(ctx context.Context) ([]protocol.Device, error)
	UpdateDevice(ctx context.Context, d protocol.Device) error
}

// adminCaller resolves the session and checks the capability. It writes the refusal itself.
func (s *Server) adminCaller(w http.ResponseWriter, r *http.Request, cap auth.Capability) *auth.User {
	u, _ := s.caller(r)
	if u == nil {
		writeAuth(w)
		return nil
	}
	if !u.Can(cap) {
		// 403 and not 404: the person is signed in and the screen exists, they simply may
		// not do this. Hiding the screen is the panel's job, not the API's.
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية لهذا الإجراء"})
		return nil
	}
	return u
}

func (s *Server) adminStore() (auth.Admin, bool) {
	lazy, ok := s.Auth.(*auth.Lazy)
	if !ok {
		if a, ok := s.Auth.(auth.Admin); ok {
			return a, true
		}
		return nil, false
	}
	return lazy.Admin()
}

// adminUserRow is what the screen needs and nothing else. It exists so a field added to the
// stored user tomorrow cannot end up in a response by accident.
type adminUserRow struct {
	ID       string   `json:"id"`
	Username string   `json:"username"`
	Name     string   `json:"name"`
	Role     string   `json:"role"`
	Company  string   `json:"company"`
	Group    string   `json:"group"`
	Devices  []string `json:"devices"`
	Disabled bool     `json:"disabled"`
}

// adminData is one read for the whole screen: companies, people and devices. Three round trips
// to draw one page is three chances for one of them to be slow while the page says nothing.
func (s *Server) adminData(w http.ResponseWriter, r *http.Request) {
	u := s.adminCaller(w, r, auth.CapUsers)
	if u == nil {
		return
	}
	adm, ok := s.adminStore()
	if !ok {
		s.notReady(w)
		return
	}
	companies, err := adm.ListCompanies(r.Context())
	if err != nil {
		s.Log.Error("admin companies", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة الشركات"})
		return
	}
	users, err := adm.ListUsers(r.Context())
	if err != nil {
		s.Log.Error("admin users", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة المستخدمين"})
		return
	}
	// A manager sees only its own company's people; admin sees everyone. The rows are a view,
	// not the stored struct: marshalling auth.User directly would put the password salt and
	// hash into a browser response, which is a leak nobody would notice in a screenshot.
	visible := make([]adminUserRow, 0, len(users))
	for _, x := range users {
		if u.Role == auth.RoleAdmin || x.Company == u.Company {
			visible = append(visible, adminUserRow{
				ID: x.ID, Username: x.Username, Name: x.Name, Role: string(x.Role),
				Company: x.Company, Group: x.Group, Devices: x.Devices, Disabled: x.Disabled,
			})
		}
	}
	out := map[string]any{"companies": companies, "users": visible}
	if s.Devices != nil {
		if devices, derr := s.Devices.Devices(r.Context()); derr == nil {
			kept := make([]protocol.Device, 0, len(devices))
			for _, d := range devices {
				if u.Role == auth.RoleAdmin || d.Company == u.Company {
					kept = append(kept, d)
				}
			}
			out["devices"] = kept
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type adminUserBody struct {
	Username string   `json:"username"`
	Name     string   `json:"name"`
	Role     string   `json:"role"`
	Company  string   `json:"company"`
	Group    string   `json:"group"`
	Password string   `json:"password"`
	Devices  []string `json:"devices"`
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "طلب غير صالح"})
		return false
	}
	return true
}

// adminCreateUser creates a person. A password is generated when the form leaves it empty, and
// returned once: the screen shows it and it is never stored in plaintext anywhere.
func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	actor := s.adminCaller(w, r, auth.CapUsers)
	if actor == nil {
		return
	}
	var body adminUserBody
	if !decodeBody(w, r, &body) {
		return
	}
	role := auth.Role(strings.TrimSpace(body.Role))
	if !auth.ValidRole(string(role)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "دور غير معروف"})
		return
	}
	if !auth.CanGrantRole(actor, role) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية منح هذا الدور"})
		return
	}
	if !auth.CanManageCompany(actor, body.Company) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية على هذه الشركة"})
		return
	}
	password := body.Password
	generated := false
	if password == "" {
		p, err := auth.GeneratePassword()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "تعذّر توليد كلمة مرور"})
			return
		}
		password, generated = p, true
	}
	// The plan is checked before anything is written. A company that bought three seats gets
	// three, and the refusal says which limit it hit rather than only that it failed.
	if b, ok := s.billingStore(); ok {
		if sub, serr := b.Subscription(r.Context(), body.Company); serr == nil {
			plans, perr := b.ListPlans(r.Context())
			if perr == nil {
				for _, pl := range plans {
					if pl.ID != sub.PlanID {
						continue
					}
					if lerr := auth.CheckUserLimit(pl, sub.Users); lerr != nil {
						var lim *auth.ErrPlanLimit
						if errors.As(lerr, &lim) {
							writeJSON(w, http.StatusConflict, map[string]any{
								"error": "خطة " + pl.Name + " تسمح بـ " + strconv.Itoa(lim.Limit) + " مستخدمين، والشركة عندها " + strconv.Itoa(lim.Used) + ".",
							})
							return
						}
					}
				}
			}
		}
	}
	person, err := auth.NewUser(body.Username, body.Name, role, body.Company, body.Group, password)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	person.Devices = body.Devices
	adm, ok := s.adminStore()
	if !ok {
		s.notReady(w)
		return
	}
	if err := adm.CreateUser(r.Context(), person, password); err != nil {
		switch {
		case errors.Is(err, auth.ErrExists):
			writeJSON(w, http.StatusConflict, map[string]any{"error": "اسم المستخدم مستخدم بالفعل"})
		default:
			s.Log.Error("create user", "err", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر إنشاء المستخدم"})
		}
		return
	}
	s.audit("user.created", person.Username, actor.Username+" أنشأ "+person.Username+" بدور "+string(role))
	writeJSON(w, http.StatusOK, map[string]any{
		"user":      userView(person),
		"password":  passwordOnly(generated, password),
		"generated": generated,
	})
}

// passwordOnly returns the password when the server generated it. A password the admin typed is
// theirs already and is not echoed back.
func passwordOnly(generated bool, password string) string {
	if generated {
		return password
	}
	return ""
}

func (s *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	actor := s.adminCaller(w, r, auth.CapUsers)
	if actor == nil {
		return
	}
	id := r.PathValue("id")
	adm, ok := s.adminStore()
	if !ok {
		s.notReady(w)
		return
	}
	target, err := adm.UserByID(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "مستخدم غير موجود"})
		return
	}
	if !auth.CanManageCompany(actor, target.Company) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "مستخدم غير موجود"})
		return
	}
	var body adminUserBody
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Role != "" {
		role := auth.Role(body.Role)
		if !auth.ValidRole(string(role)) || !auth.CanGrantRole(actor, role) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية منح هذا الدور"})
			return
		}
		target.Role = role
	}
	if body.Name != "" {
		target.Name = body.Name
	}
	if body.Company != "" {
		if !auth.CanManageCompany(actor, body.Company) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية على هذه الشركة"})
			return
		}
		target.Company = body.Company
	}
	target.Group = body.Group
	if err := adm.UpdateUser(r.Context(), target); err != nil {
		s.Log.Error("update user", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر تحديث المستخدم"})
		return
	}
	if body.Devices != nil {
		if err := adm.SetDevices(r.Context(), target.ID, body.Devices); err != nil {
			s.Log.Error("set devices", "err", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر تحديث الأجهزة"})
			return
		}
	}
	s.audit("user.updated", target.Username, actor.Username+" حدّث "+target.Username)
	writeJSON(w, http.StatusOK, map[string]any{"user": userView(target)})
}

func (s *Server) adminResetPassword(w http.ResponseWriter, r *http.Request) {
	actor := s.adminCaller(w, r, auth.CapUsers)
	if actor == nil {
		return
	}
	adm, ok := s.adminStore()
	if !ok {
		s.notReady(w)
		return
	}
	target, err := adm.UserByID(r.PathValue("id"))
	if err != nil || !auth.CanManageCompany(actor, target.Company) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "مستخدم غير موجود"})
		return
	}
	password, err := auth.GeneratePassword()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "تعذّر توليد كلمة مرور"})
		return
	}
	if err := adm.SetPassword(r.Context(), target.ID, password); err != nil {
		s.Log.Error("reset password", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر تصفير كلمة المرور"})
		return
	}
	s.audit("user.password", target.Username, actor.Username+" صفّر كلمة مرور "+target.Username)
	writeJSON(w, http.StatusOK, map[string]any{"password": password})
}

func (s *Server) adminSetDisabled(w http.ResponseWriter, r *http.Request) {
	actor := s.adminCaller(w, r, auth.CapUsers)
	if actor == nil {
		return
	}
	var body struct {
		Disabled bool `json:"disabled"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	adm, ok := s.adminStore()
	if !ok {
		s.notReady(w)
		return
	}
	target, err := adm.UserByID(r.PathValue("id"))
	if err != nil || !auth.CanManageCompany(actor, target.Company) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "مستخدم غير موجود"})
		return
	}
	if target.ID == actor.ID {
		// Locking yourself out of the only account that can undo it is not a feature.
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "لا يمكنك تعطيل حسابك أنت"})
		return
	}
	if err := adm.SetDisabled(r.Context(), target.ID, body.Disabled); err != nil {
		s.Log.Error("disable user", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر تغيير حالة الحساب"})
		return
	}
	state := "فعّل"
	if body.Disabled {
		state = "عطّل"
	}
	s.audit("user.disabled", target.Username, actor.Username+" "+state+" حساب "+target.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "disabled": body.Disabled})
}

func (s *Server) adminUpdateDevice(w http.ResponseWriter, r *http.Request) {
	actor := s.adminCaller(w, r, auth.CapDevices)
	if actor == nil {
		return
	}
	if s.Devices == nil {
		s.notReady(w)
		return
	}
	imei := r.PathValue("imei")
	d, ok := s.Reg.Get(imei)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "جهاز غير موجود"})
		return
	}
	if actor.Role != auth.RoleAdmin && d.Company != actor.Company {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "جهاز غير موجود"})
		return
	}
	var body struct {
		Plate   string `json:"plate"`
		Model   string `json:"model"`
		Owner   string `json:"owner"`
		Company string `json:"company"`
		Group   string `json:"group"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Company != "" && !auth.CanManageCompany(actor, body.Company) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية على هذه الشركة"})
		return
	}
	next := d
	if body.Plate != "" {
		next.Plate = body.Plate
	}
	if body.Model != "" {
		next.Model = body.Model
	}
	if body.Owner != "" {
		next.Owner = body.Owner
	}
	if body.Company != "" {
		next.Company = body.Company
	}
	next.Group = body.Group
	if err := s.Devices.UpdateDevice(r.Context(), next); err != nil {
		s.Log.Error("update device", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر تحديث الجهاز"})
		return
	}
	// The registry is a copy of the table: a change that is not reflected in it is a change the
	// running service does not see until the next restart.
	if devices, derr := s.Devices.Devices(r.Context()); derr == nil {
		s.Reg.Reset(devices)
	}
	s.audit("device.updated", next.Key(), actor.Username+" حدّث الجهاز "+next.Key())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// audit writes one line into the event log. It is deliberately best-effort: a failure to record
// must not undo a change that already happened, and the caller is told nothing about it.
func (s *Server) audit(kind, device, detail string) {
	if s.Store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.Store.SaveEvent(ctx, store.Event{At: time.Now().UTC(), Kind: kind, Device: device, Detail: detail})
}

// adminCreateCompany adds a tenant. Only an admin may: a manager creating companies would be a
// manager escaping its own scope one row at a time.
func (s *Server) adminCreateCompany(w http.ResponseWriter, r *http.Request) {
	actor, _ := s.caller(r)
	if actor == nil {
		writeAuth(w)
		return
	}
	if !actor.Can(auth.CapTenants) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية إنشاء شركة"})
		return
	}
	var body struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	id := strings.ToLower(strings.TrimSpace(body.ID))
	if id == "" || len(id) > 40 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "معرّف الشركة مطلوب (حتى ٤٠ حرفًا)"})
		return
	}
	for _, r := range id {
		if !(r == '-' || r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "المعرّف بحروف لاتينية صغيرة وأرقام وشرطة فقط"})
			return
		}
	}
	adm, ok := s.adminStore()
	if !ok {
		s.notReady(w)
		return
	}
	if err := adm.CreateCompany(r.Context(), id, strings.TrimSpace(body.Name)); err != nil {
		if errors.Is(err, auth.ErrExists) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "توجد شركة بهذا المعرّف"})
			return
		}
		s.Log.Error("create company", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر إنشاء الشركة"})
		return
	}
	s.audit("company.created", id, actor.Username+" أنشأ شركة "+id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

// adminDeleteUser removes a person entirely. Disabling is the normal answer for someone who
// left; this is for a mistake - a test account, a duplicate, a typo - and it refuses to remove
// the account doing the removing.
func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor := s.adminCaller(w, r, auth.CapUsers)
	if actor == nil {
		return
	}
	adm, ok := s.adminStore()
	if !ok {
		s.notReady(w)
		return
	}
	target, err := adm.UserByID(r.PathValue("id"))
	if err != nil || !auth.CanManageCompany(actor, target.Company) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "مستخدم غير موجود"})
		return
	}
	if target.ID == actor.ID {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "لا يمكنك حذف حسابك أنت"})
		return
	}
	if err := adm.DeleteUser(r.Context(), target.ID); err != nil {
		s.Log.Error("delete user", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر حذف المستخدم"})
		return
	}
	s.audit("user.deleted", target.Username, actor.Username+" حذف "+target.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

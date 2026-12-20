package ingest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/karim/tracker/internal/protocol"
)

// The administration API is where a wrong check turns into a client seeing another client's
// fleet, so these tests are about refusals first and features second.

type fakeDevices struct {
	items   []protocol.Device
	updates []protocol.Device
}

func (f *fakeDevices) Devices(ctx context.Context) ([]protocol.Device, error) { return f.items, nil }

func (f *fakeDevices) UpdateDevice(ctx context.Context, d protocol.Device) error {
	f.updates = append(f.updates, d)
	for i := range f.items {
		if f.items[i].IMEI == d.IMEI {
			f.items[i] = d
		}
	}
	return nil
}

func adminServer(t *testing.T) (*Server, *fakeDevices) {
	t.Helper()
	s, _ := newPanelServer(t)
	fd := &fakeDevices{items: []protocol.Device{
		{IMEI: "111", ID: "karim-phone", Plate: "P1", Company: "karim", Group: "demo"},
		{IMEI: "333", ID: "other-truck", Plate: "P3", Company: "other", Group: "demo"},
	}}
	s.Devices = fd
	return s, fd
}

func post(t *testing.T, h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	h.ServeHTTP(rec, req)
	return rec
}

func TestAdminScreenIsClosedToRolesWithoutUsersManage(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	for _, role := range []string{"supervisor", "dispatcher", "client", "viewer"} {
		token := login(t, h, role)
		if rec := get(t, h, "/api/admin/data", token); rec.Code != http.StatusForbidden {
			t.Errorf("%s got %d on the admin screen, want 403", role, rec.Code)
		}
	}
	if rec := get(t, h, "/api/admin/data", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous got %d, want 401", rec.Code)
	}
	if rec := get(t, h, "/api/admin/data", login(t, h, "manager")); rec.Code != http.StatusOK {
		t.Errorf("manager got %d, want 200", rec.Code)
	}
}

// A manager runs one company. It must not see, create in, or touch another.
func TestManagerCannotReachAnotherCompany(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	token := login(t, h, "manager")

	rec := get(t, h, "/api/admin/data", token)
	var data struct {
		Users []struct {
			Username string `json:"username"`
			Company  string `json:"company"`
		} `json:"users"`
		Devices []struct {
			ID string `json:"id"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, u := range data.Users {
		if u.Company != "karim" {
			t.Errorf("manager sees %s from company %q", u.Username, u.Company)
		}
	}
	for _, d := range data.Devices {
		if d.ID == "other-truck" {
			t.Error("manager sees another company's device in the admin screen")
		}
	}

	// Creating a person in another company is refused.
	body := `{"username":"spy","name":"spy","role":"viewer","company":"other","group":""}`
	if rec := post(t, h, "/api/admin/users", token, body); rec.Code != http.StatusForbidden {
		t.Errorf("manager created a user in another company: %d", rec.Code)
	}

	// Promoting itself to admin is refused.
	body = `{"username":"manager","name":"x","role":"admin","company":"karim"}`
	if rec := post(t, h, "/api/admin/users/manager", token, body); rec.Code != http.StatusForbidden {
		t.Errorf("manager granted itself admin: %d", rec.Code)
	}
}

func TestAdminCreatesUserWhoCanThenSignIn(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	token := login(t, h, "admin")

	body := `{"username":"NewPerson","name":"شخص جديد","role":"client","company":"karim","group":"","devices":["karim-phone"]}`
	rec := post(t, h, "/api/admin/users", token, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("create user: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Password  string `json:"password"`
		Generated bool   `json:"generated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.Generated || out.Password == "" {
		t.Fatalf("no generated password came back: %+v", out)
	}

	// The username is stored lower-case and the person can sign in with the generated password.
	rec = post(t, h, "/api/login", "", `{"username":"newperson","password":"`+out.Password+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("the new person cannot sign in: %d %s", rec.Code, rec.Body.String())
	}

	// And sees exactly the device it was assigned.
	var loginOut struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loginOut); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	rec = get(t, h, "/api/my/devices", loginOut.Token)
	if !strings.Contains(rec.Body.String(), "karim-phone") || strings.Contains(rec.Body.String(), "other-truck") {
		t.Fatalf("the new client sees the wrong fleet: %s", rec.Body.String())
	}
}

func TestDisabledAccountCannotSignIn(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")

	body := `{"username":"temp","name":"مؤقت","role":"viewer","company":"karim","group":""}`
	rec := post(t, h, "/api/admin/users", admin, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Password string `json:"password"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)

	if rec := post(t, h, "/api/admin/users/"+out.User.ID+"/disabled", admin, `{"disabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body.String())
	}
	rec = post(t, h, "/api/login", "", `{"username":"temp","password":"`+out.Password+`"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("a disabled account signed in: %d", rec.Code)
	}
	// The refusal must be the same one a wrong password gets: whether an account exists is
	// not something an unauthenticated caller learns.
	if !strings.Contains(rec.Body.String(), "اسم المستخدم أو كلمة المرور غير صحيحة") {
		t.Fatalf("the refusal says something different: %s", rec.Body.String())
	}
}

func TestAdminCannotDisableItself(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")
	me := get(t, h, "/api/me", admin)
	var who struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	_ = json.Unmarshal(me.Body.Bytes(), &who)
	if who.User.ID == "" {
		t.Fatalf("no id in /api/me: %s", me.Body.String())
	}
	if rec := post(t, h, "/api/admin/users/"+who.User.ID+"/disabled", admin, `{"disabled":true}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("an admin disabled itself: %d %s", rec.Code, rec.Body.String())
	}
}

func TestPasswordResetReplacesTheOldPassword(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")

	body := `{"username":"reset","name":"تصفير","role":"viewer","company":"karim","group":""}`
	rec := post(t, h, "/api/admin/users", admin, body)
	var out struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Password string `json:"password"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	old := out.Password

	rec = post(t, h, "/api/admin/users/"+out.User.ID+"/password", admin, `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", rec.Code, rec.Body.String())
	}
	var pw struct {
		Password string `json:"password"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pw)
	if pw.Password == "" || pw.Password == old {
		t.Fatalf("the reset did not produce a new password: %+v", pw)
	}
	if rec := post(t, h, "/api/login", "", `{"username":"reset","password":"`+old+`"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the old password still works: %d", rec.Code)
	}
	if rec := post(t, h, "/api/login", "", `{"username":"reset","password":"`+pw.Password+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("the new password does not work: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDeviceUpdateStaysInsideTheCompany(t *testing.T) {
	s, fd := adminServer(t)
	h := s.Handler()
	manager := login(t, h, "manager")

	if rec := post(t, h, "/api/admin/devices/333", manager, `{"plate":"HACK","company":"other"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("manager edited another company's device: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(t, h, "/api/admin/devices/111", manager, `{"plate":"ج د ي 1234","group":"demo"}`); rec.Code != http.StatusOK {
		t.Fatalf("manager could not edit its own device: %d %s", rec.Code, rec.Body.String())
	}
	if len(fd.updates) != 1 || fd.updates[0].Plate != "ج د ي 1234" {
		t.Fatalf("the update did not reach the store: %+v", fd.updates)
	}
	if d, ok := s.Reg.Get("111"); !ok || d.Plate != "ج د ي 1234" {
		t.Fatalf("the registry was not refreshed after the update: %+v %v", d, ok)
	}
}

// The screen needs a person's name and role, not their password verifier. Marshalling the
// stored struct straight into a response would hand the salt and hash to any admin browser, and
// a leak that looks like a normal page is the one nobody reports.
func TestAdminDataNeverCarriesPasswordMaterial(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	rec := get(t, h, "/api/admin/data", login(t, h, "admin"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"Hash", "Salt", "hash", "salt", "Iterations"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("the admin data response contains %q", forbidden)
		}
	}
	var data struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(data.Users) == 0 || data.Users[0].Username == "" || data.Users[0].ID == "" {
		t.Fatalf("the rows are not shaped for the screen: %+v", data.Users)
	}
}

// Deleting is for a mistake, and it must not be a way to remove the account doing the deleting.
func TestDeleteUserRemovesTheAccountAndRefusesSelf(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")

	body := `{"username":"mistake","name":"خطأ","role":"viewer","company":"karim","group":""}`
	rec := post(t, h, "/api/admin/users", admin, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Password string `json:"password"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)

	// The account works before the delete...
	if rec := post(t, h, "/api/login", "", `{"username":"mistake","password":"`+out.Password+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("the new account cannot sign in: %d", rec.Code)
	}
	// ...and is gone after it, including its sessions.
	del := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/admin/users/"+out.User.ID, nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	h.ServeHTTP(del, req)
	if del.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", del.Code, del.Body.String())
	}
	if rec := post(t, h, "/api/login", "", `{"username":"mistake","password":"`+out.Password+`"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a deleted account can still sign in: %d", rec.Code)
	}

	// The admin cannot delete itself.
	me := get(t, h, "/api/me", admin)
	var who struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	_ = json.Unmarshal(me.Body.Bytes(), &who)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/admin/users/"+who.User.ID, nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("an admin deleted itself: %d", rec.Code)
	}
}

// A disabled account must still be manageable. Refusing the lookup for a disabled person made
// them impossible to re-enable or delete - the admin screen said "no such user" about a row it
// was showing a second earlier.
func TestDisabledUserCanStillBeManaged(t *testing.T) {
	s, _ := adminServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")

	body := `{"username":"managed","name":"مدار","role":"viewer","company":"karim","group":""}`
	rec := post(t, h, "/api/admin/users", admin, body)
	var out struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Password string `json:"password"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)

	// Sign in, then disable: the live session must stop working immediately.
	loginRec := post(t, h, "/api/login", "", `{"username":"managed","password":"`+out.Password+`"}`)
	var sess struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &sess)
	if sess.Token == "" {
		t.Fatalf("no session: %s", loginRec.Body.String())
	}
	if rec := post(t, h, "/api/admin/users/"+out.User.ID+"/disabled", admin, `{"disabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body.String())
	}
	if rec := get(t, h, "/api/my/devices", sess.Token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a disabled account's session still works: %d", rec.Code)
	}

	// Re-enabling a disabled account must work, and so must deleting it.
	if rec := post(t, h, "/api/admin/users/"+out.User.ID+"/disabled", admin, `{"disabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("re-enable: %d %s", rec.Code, rec.Body.String())
	}
	del := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/admin/users/"+out.User.ID, nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	h.ServeHTTP(del, req)
	if del.Code != http.StatusOK {
		t.Fatalf("delete a re-enabled account: %d %s", del.Code, del.Body.String())
	}
}

package ingest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/karim/tracker/internal/auth"
)

// Money and limits. The tests here are about the two ways this goes wrong: a company getting
// more than it bought, and an invoice being settled twice or by someone who may not settle it.

func billingServer(t *testing.T) (*Server, *auth.Memory) {
	t.Helper()
	s, _ := newPanelServer(t)
	acc := s.Auth.(*auth.Memory)
	// karim is on the basic plan so the limit can be reached.
	if err := acc.SetSubscription(context.Background(), auth.Subscription{
		CompanyID: "karim", PlanID: "basic", Status: "active",
	}); err != nil {
		t.Fatalf("set plan: %v", err)
	}
	return s, acc
}

func TestUserCreationStopsAtThePlanLimit(t *testing.T) {
	s, acc := billingServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")

	// The fixture already holds more people than the basic plan allows, so the next one is
	// refused - and the refusal names the limit instead of only failing.
	body := `{"username":"extra","name":"زائد","role":"viewer","company":"karim","group":""}`
	rec := post(t, h, "/api/admin/users", admin, body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "تسمح بـ") {
		t.Fatalf("the refusal does not name the limit: %s", rec.Body.String())
	}

	// On a bigger plan the same request succeeds.
	if err := acc.SetSubscription(context.Background(), auth.Subscription{
		CompanyID: "karim", PlanID: "fleet", Status: "active",
	}); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if rec := post(t, h, "/api/admin/users", admin, body); rec.Code != http.StatusOK {
		t.Fatalf("on the unlimited plan the user was refused: %d %s", rec.Code, rec.Body.String())
	}
}

func TestOnlyTheOwnerChangesAPlan(t *testing.T) {
	s, _ := billingServer(t)
	h := s.Handler()
	manager := login(t, h, "manager")
	admin := login(t, h, "admin")

	body := `{"company":"karim","plan":"fleet","status":"active"}`
	if rec := post(t, h, "/api/admin/subscriptions", manager, body); rec.Code != http.StatusForbidden {
		t.Fatalf("a manager changed its own plan: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(t, h, "/api/admin/subscriptions", admin, body); rec.Code != http.StatusOK {
		t.Fatalf("the owner could not change the plan: %d %s", rec.Code, rec.Body.String())
	}
	// A plan that does not exist is refused: a company on no plan would have no limits at all.
	if rec := post(t, h, "/api/admin/subscriptions", admin, `{"company":"karim","plan":"gold"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown plan was accepted: %d", rec.Code)
	}
}

func TestInvoiceIsIssuedOnceAndPaidOnce(t *testing.T) {
	s, _ := billingServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")

	if rec := post(t, h, "/api/admin/invoices", admin, `{"company":"karim","amount_cents":25000,"note":"اشتراك ديسمبر"}`); rec.Code != http.StatusOK {
		t.Fatalf("issue: %d %s", rec.Code, rec.Body.String())
	}
	rec := get(t, h, "/api/admin/billing?company=karim", admin)
	var data struct {
		Invoices []struct {
			ID     string `json:"id"`
			Number string `json:"number"`
			PaidOn string `json:"paid_on"`
		} `json:"invoices"`
		Plans []struct {
			ID         string `json:"id"`
			PriceCents *int   `json:"price_cents"`
		} `json:"plans"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(data.Invoices) != 1 || data.Invoices[0].PaidOn != "" {
		t.Fatalf("the invoice was not recorded unpaid: %+v", data.Invoices)
	}
	if len(data.Plans) == 0 {
		t.Fatal("no plans came back")
	}
	// A price nobody decided is null, not zero: a number here would be quoted to a customer.
	for _, p := range data.Plans {
		if p.PriceCents != nil {
			t.Fatalf("plan %s carries a price nobody set: %d", p.ID, *p.PriceCents)
		}
	}

	id := data.Invoices[0].ID
	if rec := post(t, h, "/api/admin/invoices/"+id+"/paid", admin, `{"method":"تحويل بنكي"}`); rec.Code != http.StatusOK {
		t.Fatalf("mark paid: %d %s", rec.Code, rec.Body.String())
	}
	// The second time is refused: two payment dates would rewrite when the money arrived.
	if rec := post(t, h, "/api/admin/invoices/"+id+"/paid", admin, `{"method":"تحويل بنكي"}`); rec.Code != http.StatusConflict {
		t.Fatalf("an invoice was paid twice: %d %s", rec.Code, rec.Body.String())
	}
}

func TestManagerCannotReadAnotherCompanysBilling(t *testing.T) {
	s, _ := billingServer(t)
	h := s.Handler()
	manager := login(t, h, "manager")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/billing?company=other", nil)
	req.Header.Set("Authorization", "Bearer "+manager)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a manager read another company's billing: %d %s", rec.Code, rec.Body.String())
	}
}

// An invoice issued by mistake has to be voidable, and one already settled must not be: the
// record of money that arrived is not something an operator gets to erase.
func TestVoidingAnInvoice(t *testing.T) {
	s, _ := billingServer(t)
	h := s.Handler()
	admin := login(t, h, "admin")

	if rec := post(t, h, "/api/admin/invoices", admin, `{"company":"karim","amount_cents":1000}`); rec.Code != http.StatusOK {
		t.Fatalf("issue: %d %s", rec.Code, rec.Body.String())
	}
	rec := get(t, h, "/api/admin/billing?company=karim", admin)
	var data struct {
		Invoices []struct {
			ID string `json:"id"`
		} `json:"invoices"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &data)
	if len(data.Invoices) != 1 {
		t.Fatalf("expected one invoice, got %d", len(data.Invoices))
	}
	id := data.Invoices[0].ID

	del := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/admin/invoices/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	h.ServeHTTP(del, req)
	if del.Code != http.StatusOK {
		t.Fatalf("void: %d %s", del.Code, del.Body.String())
	}

	// A settled invoice is not voidable.
	if rec := post(t, h, "/api/admin/invoices", admin, `{"company":"karim","amount_cents":2000}`); rec.Code != http.StatusOK {
		t.Fatalf("issue second: %d", rec.Code)
	}
	rec = get(t, h, "/api/admin/billing?company=karim", admin)
	_ = json.Unmarshal(rec.Body.Bytes(), &data)
	id = data.Invoices[0].ID
	if rec := post(t, h, "/api/admin/invoices/"+id+"/paid", admin, `{"method":"تحويل بنكي"}`); rec.Code != http.StatusOK {
		t.Fatalf("pay: %d", rec.Code)
	}
	del = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/admin/invoices/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	h.ServeHTTP(del, req)
	if del.Code != http.StatusConflict {
		t.Fatalf("a paid invoice was voided: %d %s", del.Code, del.Body.String())
	}
}

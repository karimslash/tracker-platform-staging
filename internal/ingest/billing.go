package ingest

import (
	"errors"
	"net/http"
	"strings"

	"github.com/karim/tracker/internal/auth"
)

// The plans screen's API. Reading a company's plan is allowed to whoever runs that company;
// changing a plan, issuing an invoice or marking one paid is the platform owner's job, because
// it is the one place where a company could give itself more than it bought.

func (s *Server) billingStore() (auth.Billing, bool) {
	if lazy, ok := s.Auth.(*auth.Lazy); ok {
		return lazy.Billing()
	}
	if b, ok := s.Auth.(auth.Billing); ok {
		return b, true
	}
	return nil, false
}

// billingData answers the plans card for one company in one read.
func (s *Server) billingData(w http.ResponseWriter, r *http.Request) {
	actor, _ := s.caller(r)
	if actor == nil {
		writeAuth(w)
		return
	}
	company := strings.TrimSpace(r.URL.Query().Get("company"))
	if company == "" {
		company = actor.Company
	}
	if actor.Role != auth.RoleAdmin && company != actor.Company {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية على هذه الشركة"})
		return
	}
	b, ok := s.billingStore()
	if !ok {
		s.notReady(w)
		return
	}
	plans, err := b.ListPlans(r.Context())
	if err != nil {
		s.Log.Error("list plans", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة الخطط"})
		return
	}
	sub, err := b.Subscription(r.Context(), company)
	if err != nil && !errors.Is(err, auth.ErrNotFound) {
		s.Log.Error("subscription", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة الاشتراك"})
		return
	}
	invoices, err := b.ListInvoices(r.Context(), company)
	if invoices == nil {
		invoices = []auth.Invoice{}
	}
	if err != nil {
		s.Log.Error("invoices", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة الفواتير"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"company":      company,
		"plans":        plans,
		"subscription": sub,
		"invoices":     invoices,
		"can_change":   actor.Can(auth.CapTenants),
	})
}

// adminSetSubscription puts a company on a plan.
func (s *Server) adminSetSubscription(w http.ResponseWriter, r *http.Request) {
	actor, _ := s.caller(r)
	if actor == nil {
		writeAuth(w)
		return
	}
	if !actor.Can(auth.CapTenants) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية تغيير الخطة"})
		return
	}
	var body struct {
		Company  string `json:"company"`
		Plan     string `json:"plan"`
		Status   string `json:"status"`
		RenewsOn string `json:"renews_on"`
		Note     string `json:"note"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Company == "" || body.Plan == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "الشركة والخطة مطلوبتان"})
		return
	}
	if body.Status == "" {
		body.Status = "active"
	}
	if body.RenewsOn != "" {
		if _, ok := parseDay(body.RenewsOn, s.reportLoc()); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "تاريخ التجديد غير صالح، الصيغة سنة-شهر-يوم"})
			return
		}
	}
	switch body.Status {
	case "trial", "active", "past_due", "canceled":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "حالة اشتراك غير معروفة"})
		return
	}
	b, ok := s.billingStore()
	if !ok {
		s.notReady(w)
		return
	}
	// A plan that does not exist would leave a company with no limits at all.
	plans, err := b.ListPlans(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر قراءة الخطط"})
		return
	}
	found := false
	for _, p := range plans {
		if p.ID == body.Plan {
			found = true
		}
	}
	if !found {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "خطة غير معروفة"})
		return
	}
	if err := b.SetSubscription(r.Context(), auth.Subscription{
		CompanyID: body.Company, PlanID: body.Plan, Status: body.Status,
		RenewsOn: body.RenewsOn, Note: body.Note,
	}); err != nil {
		s.Log.Error("set subscription", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر حفظ الاشتراك"})
		return
	}
	s.audit("subscription.updated", body.Company, actor.Username+" وضع "+body.Company+" على خطة "+body.Plan)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// adminCreateInvoice records a bill. No money moves here: the invoice exists so that a transfer
// has something to point at.
func (s *Server) adminCreateInvoice(w http.ResponseWriter, r *http.Request) {
	actor, _ := s.caller(r)
	if actor == nil {
		writeAuth(w)
		return
	}
	if !actor.Can(auth.CapTenants) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية إصدار فاتورة"})
		return
	}
	var body struct {
		Company     string `json:"company"`
		AmountCents int    `json:"amount_cents"`
		DueOn       string `json:"due_on"`
		Note        string `json:"note"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Company == "" || body.AmountCents <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "الشركة والمبلغ مطلوبان"})
		return
	}
	if body.DueOn != "" {
		if _, ok := parseDay(body.DueOn, s.reportLoc()); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "تاريخ الاستحقاق غير صالح، الصيغة سنة-شهر-يوم"})
			return
		}
	}
	b, ok := s.billingStore()
	if !ok {
		s.notReady(w)
		return
	}
	inv := auth.Invoice{CompanyID: body.Company, AmountCents: body.AmountCents, DueOn: body.DueOn, Note: body.Note}
	if err := b.CreateInvoice(r.Context(), inv); err != nil {
		s.Log.Error("create invoice", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر إصدار الفاتورة"})
		return
	}
	s.audit("invoice.created", body.Company, actor.Username+" أصدر فاتورة لـ "+body.Company)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// adminMarkInvoicePaid records that a transfer arrived.
func (s *Server) adminMarkInvoicePaid(w http.ResponseWriter, r *http.Request) {
	actor, _ := s.caller(r)
	if actor == nil {
		writeAuth(w)
		return
	}
	if !actor.Can(auth.CapTenants) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية تسجيل دفعة"})
		return
	}
	var body struct {
		Method string `json:"method"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Method == "" {
		body.Method = "تحويل بنكي"
	}
	b, ok := s.billingStore()
	if !ok {
		s.notReady(w)
		return
	}
	err := b.MarkInvoicePaid(r.Context(), r.PathValue("id"), body.Method)
	switch {
	case errors.Is(err, auth.ErrAlreadyPaid):
		writeJSON(w, http.StatusConflict, map[string]any{"error": "الفاتورة مسجّلة مدفوعة بالفعل"})
		return
	case errors.Is(err, auth.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "فاتورة غير موجودة"})
		return
	case err != nil:
		s.Log.Error("mark invoice paid", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر تسجيل الدفعة"})
		return
	}
	s.audit("invoice.paid", r.PathValue("id"), actor.Username+" سجّل دفعة")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// adminDeleteInvoice voids an invoice issued by mistake. A paid one is refused: the record of
// money that arrived is not something an operator should be able to erase.
func (s *Server) adminDeleteInvoice(w http.ResponseWriter, r *http.Request) {
	actor, _ := s.caller(r)
	if actor == nil {
		writeAuth(w)
		return
	}
	if !actor.Can(auth.CapTenants) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "لا تملك صلاحية إلغاء فاتورة"})
		return
	}
	b, ok := s.billingStore()
	if !ok {
		s.notReady(w)
		return
	}
	err := b.DeleteInvoice(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, auth.ErrAlreadyPaid):
		writeJSON(w, http.StatusConflict, map[string]any{"error": "لا يمكن إلغاء فاتورة مسجّلة مدفوعة"})
		return
	case errors.Is(err, auth.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "فاتورة غير موجودة"})
		return
	case err != nil:
		s.Log.Error("delete invoice", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "تعذّر إلغاء الفاتورة"})
		return
	}
	s.audit("invoice.deleted", r.PathValue("id"), actor.Username+" ألغى فاتورة")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

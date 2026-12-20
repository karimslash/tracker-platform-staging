package auth

import (
	"context"
	"sort"
)

// The in-memory billing store, for handler tests. It enforces the same rules as the database
// version: the tests are about the handler's decisions, not about SQL.

func (m *Memory) ensurePlans() {
	if m.plans != nil {
		return
	}
	m.plans = map[string]Plan{
		"basic": {ID: "basic", Name: "الأساسية", MaxDevices: 5, MaxUsers: 3, Features: []string{"positions", "trips"}, Currency: "SAR"},
		"pro":   {ID: "pro", Name: "الاحترافية", MaxDevices: 25, MaxUsers: 10, Features: []string{"positions", "trips", "reports", "alerts"}, Currency: "SAR"},
		"fleet": {ID: "fleet", Name: "الأسطول", Features: []string{"positions", "trips", "reports", "alerts", "commands", "api"}, Currency: "SAR"},
	}
	m.subs = map[string]Subscription{}
}

// ListPlans returns the built-in plans in order.
func (m *Memory) ListPlans(ctx context.Context) ([]Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensurePlans()
	out := []Plan{m.plans["basic"], m.plans["pro"], m.plans["fleet"]}
	return out, nil
}

// Subscription returns a company's plan; a company with none is on the trial.
func (m *Memory) Subscription(ctx context.Context, companyID string) (Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensurePlans()
	s, ok := m.subs[companyID]
	if !ok {
		s = Subscription{CompanyID: companyID, PlanID: "basic", Status: "trial", StartedOn: Today()}
	}
	s.Users = m.usersInCompany(companyID)
	s.Devices = m.devicesInCompany(companyID)
	return s, nil
}

// SetSubscription records a plan change.
func (m *Memory) SetSubscription(ctx context.Context, s Subscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensurePlans()
	if _, ok := m.plans[s.PlanID]; !ok {
		return ErrNotFound
	}
	m.subs[s.CompanyID] = s
	return nil
}

// ListInvoices returns a company's invoices, newest first.
func (m *Memory) ListInvoices(ctx context.Context, companyID string) ([]Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Invoice
	for _, inv := range m.invoices {
		if inv.CompanyID == companyID {
			out = append(out, inv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number > out[j].Number })
	return out, nil
}

// CreateInvoice records a bill and numbers it per company.
func (m *Memory) CreateInvoice(ctx context.Context, inv Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inv.ID == "" {
		id, err := randomHex(8)
		if err != nil {
			return err
		}
		inv.ID = "inv-" + id
	}
	if inv.Number == "" {
		n := 0
		for _, x := range m.invoices {
			if x.CompanyID == inv.CompanyID {
				n++
			}
		}
		inv.Number = inv.CompanyID + "-" + pad4(n+1)
	}
	if inv.Currency == "" {
		inv.Currency = "SAR"
	}
	if inv.IssuedOn == "" {
		inv.IssuedOn = Today()
	}
	m.invoices = append(m.invoices, inv)
	return nil
}

// MarkInvoicePaid settles an invoice once.
func (m *Memory) MarkInvoicePaid(ctx context.Context, id, method string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.invoices {
		if m.invoices[i].ID != id {
			continue
		}
		if m.invoices[i].PaidOn != "" {
			return ErrAlreadyPaid
		}
		m.invoices[i].PaidOn = Today()
		m.invoices[i].Method = method
		return nil
	}
	return ErrNotFound
}

// Usage counts what a company has now.
func (m *Memory) Usage(ctx context.Context, companyID string) (int, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.devicesInCompany(companyID), m.usersInCompany(companyID), nil
}

func (m *Memory) usersInCompany(companyID string) int {
	n := 0
	for _, u := range m.byID {
		if u.Company == companyID {
			n++
		}
	}
	return n
}

func (m *Memory) devicesInCompany(companyID string) int {
	if m.DeviceCount == nil {
		return 0
	}
	return m.DeviceCount(companyID)
}

func pad4(n int) string {
	s := "0000"
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if len(digits) == 0 {
		return s
	}
	if len(digits) >= 4 {
		return string(digits)
	}
	return s[:4-len(digits)] + string(digits)
}

var _ Billing = (*Memory)(nil)

// DeleteInvoice voids an unpaid invoice.
func (m *Memory) DeleteInvoice(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.invoices {
		if m.invoices[i].ID != id {
			continue
		}
		if m.invoices[i].PaidOn != "" {
			return ErrAlreadyPaid
		}
		m.invoices = append(m.invoices[:i], m.invoices[i+1:]...)
		return nil
	}
	return ErrNotFound
}

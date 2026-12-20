package auth

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Plan is what a company bought. Limits of zero mean unlimited, which keeps the top plan from
// needing a special case anywhere.
type Plan struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	MaxDevices int      `json:"max_devices"`
	MaxUsers   int      `json:"max_users"`
	Features   []string `json:"features"`
	// PriceCents is nil when nobody has decided the price. The screen shows "يحدد لاحقًا"
	// rather than a number the software invented.
	PriceCents *int   `json:"price_cents"`
	Currency   string `json:"currency"`
}

// Unlimited reports whether a limit is absent rather than zero.
func (p Plan) Unlimited() bool { return p.MaxDevices == 0 && p.MaxUsers == 0 }

// Subscription is a company's current plan and how it stands.
type Subscription struct {
	CompanyID string `json:"company_id"`
	PlanID    string `json:"plan_id"`
	Status    string `json:"status"`
	StartedOn string `json:"started_on"`
	RenewsOn  string `json:"renews_on"`
	Note      string `json:"note"`
	// Usage is filled by the reader, not stored: it is the count of what exists now.
	Devices int `json:"devices"`
	Users   int `json:"users"`
}

// Invoice is a bill. Money is recorded here, never collected: there is no gateway behind this.
type Invoice struct {
	ID          string `json:"id"`
	CompanyID   string `json:"company_id"`
	Number      string `json:"number"`
	AmountCents int    `json:"amount_cents"`
	Currency    string `json:"currency"`
	IssuedOn    string `json:"issued_on"`
	DueOn       string `json:"due_on"`
	PaidOn      string `json:"paid_on"`
	Method      string `json:"method"`
	Note        string `json:"note"`
}

// Paid reports whether an invoice has been settled.
func (i Invoice) Paid() bool { return i.PaidOn != "" }

// ErrPlanLimit is returned when a change would exceed what the company bought. It carries the
// numbers so the message can say what the limit is instead of only that something failed.
type ErrPlanLimit struct {
	What  string
	Limit int
	Used  int
}

func (e *ErrPlanLimit) Error() string {
	return fmt.Sprintf("auth: plan limit reached for %s (%d of %d)", e.What, e.Used, e.Limit)
}

// Billing is the part of the store the plans screen uses.
type Billing interface {
	ListPlans(ctx context.Context) ([]Plan, error)
	Subscription(ctx context.Context, companyID string) (Subscription, error)
	SetSubscription(ctx context.Context, s Subscription) error
	ListInvoices(ctx context.Context, companyID string) ([]Invoice, error)
	CreateInvoice(ctx context.Context, inv Invoice) error
	MarkInvoicePaid(ctx context.Context, id, method string) error
	// DeleteInvoice voids an invoice issued by mistake. A paid invoice cannot be voided: the
	// record of money that arrived is not something an operator should be able to erase.
	DeleteInvoice(ctx context.Context, id string) error
	// Usage counts what a company currently has, so a limit can be checked before a write.
	Usage(ctx context.Context, companyID string) (devices int, users int, err error)
}

// CheckUserLimit refuses a new person when the company is already at its plan's limit.
func CheckUserLimit(plan Plan, users int) error {
	if plan.MaxUsers == 0 {
		return nil
	}
	if users >= plan.MaxUsers {
		return &ErrPlanLimit{What: "المستخدمون", Limit: plan.MaxUsers, Used: users}
	}
	return nil
}

// CheckDeviceLimit refuses a new vehicle when the company is already at its plan's limit.
func CheckDeviceLimit(plan Plan, devices int) error {
	if plan.MaxDevices == 0 {
		return nil
	}
	if devices >= plan.MaxDevices {
		return &ErrPlanLimit{What: "الأجهزة", Limit: plan.MaxDevices, Used: devices}
	}
	return nil
}

// Today is the date a new invoice or subscription starts, in the account's own calendar. It is
// a function so tests do not depend on the day they run.
func Today() string { return time.Now().UTC().Format("2006-01-02") }

// ErrAlreadyPaid is returned when someone marks a settled invoice paid again: a second payment
// date would quietly change the record of when money arrived.
var ErrAlreadyPaid = errors.New("auth: the invoice is already paid")

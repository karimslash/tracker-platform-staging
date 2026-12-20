package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lib/pq"
)

// The billing queries. Limits are read from the plan row at the moment of the write, not cached
// in the process: a company that was downgraded a minute ago must not be able to add a vehicle
// because this process remembers the old plan.

// ListPlans returns every plan in display order.
func (p *PG) ListPlans(ctx context.Context) ([]Plan, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, name, max_devices, max_users, features, price_cents, currency
		  FROM plans ORDER BY sort, id`)
	if err != nil {
		return nil, fmt.Errorf("auth: list plans: %w", err)
	}
	defer rows.Close()
	var out []Plan
	for rows.Next() {
		var pl Plan
		var price sql.NullInt64
		if err := rows.Scan(&pl.ID, &pl.Name, &pl.MaxDevices, &pl.MaxUsers, pq.Array(&pl.Features),
			&price, &pl.Currency); err != nil {
			return nil, fmt.Errorf("auth: list plans: %w", err)
		}
		if price.Valid {
			v := int(price.Int64)
			pl.PriceCents = &v
		}
		out = append(out, pl)
	}
	return out, rows.Err()
}

// Subscription returns a company's plan with its current usage.
func (p *PG) Subscription(ctx context.Context, companyID string) (Subscription, error) {
	var s Subscription
	var renews sql.NullTime
	err := p.db.QueryRowContext(ctx, `
		SELECT company_id, plan_id, status, started_on, renews_on, note
		  FROM subscriptions WHERE company_id = $1`, companyID).
		Scan(&s.CompanyID, &s.PlanID, &s.Status, &s.StartedOn, &renews, &s.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	if err != nil {
		return Subscription{}, fmt.Errorf("auth: subscription: %w", err)
	}
	if renews.Valid {
		s.RenewsOn = renews.Time.Format("2006-01-02")
	}
	s.Devices, s.Users, err = p.Usage(ctx, companyID)
	if err != nil {
		return Subscription{}, err
	}
	return s, nil
}

// SetSubscription puts a company on a plan. It is an upsert: a company that has never had a
// subscription gets one, and one that has keeps its history in the invoices.
func (p *PG) SetSubscription(ctx context.Context, s Subscription) error {
	var renews any
	if s.RenewsOn != "" {
		renews = s.RenewsOn
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO subscriptions (company_id, plan_id, status, renews_on, note)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (company_id) DO UPDATE
		   SET plan_id = EXCLUDED.plan_id,
		       status = EXCLUDED.status,
		       renews_on = EXCLUDED.renews_on,
		       note = EXCLUDED.note`,
		s.CompanyID, s.PlanID, s.Status, renews, s.Note)
	if err != nil {
		return fmt.Errorf("auth: set subscription: %w", err)
	}
	return nil
}

// ListInvoices returns a company's invoices, newest first.
func (p *PG) ListInvoices(ctx context.Context, companyID string) ([]Invoice, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, company_id, number, amount_cents, currency,
		       issued_on::text, COALESCE(due_on::text, ''), COALESCE(paid_on::text, ''), method, note
		  FROM invoices WHERE company_id = $1
		 ORDER BY issued_on DESC, number DESC`, companyID)
	if err != nil {
		return nil, fmt.Errorf("auth: list invoices: %w", err)
	}
	defer rows.Close()
	var out []Invoice
	for rows.Next() {
		var inv Invoice
		if err := rows.Scan(&inv.ID, &inv.CompanyID, &inv.Number, &inv.AmountCents, &inv.Currency,
			&inv.IssuedOn, &inv.DueOn, &inv.PaidOn, &inv.Method, &inv.Note); err != nil {
			return nil, fmt.Errorf("auth: list invoices: %w", err)
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// CreateInvoice records a bill. The number is derived from how many the company already has, so
// two invoices issued in the same second still differ.
func (p *PG) CreateInvoice(ctx context.Context, inv Invoice) error {
	if inv.ID == "" {
		id, err := randomHex(8)
		if err != nil {
			return err
		}
		inv.ID = "inv-" + id
	}
	if inv.Number == "" {
		var n int
		if err := p.db.QueryRowContext(ctx,
			`SELECT count(*) FROM invoices WHERE company_id = $1`, inv.CompanyID).Scan(&n); err != nil {
			return fmt.Errorf("auth: invoice number: %w", err)
		}
		inv.Number = fmt.Sprintf("%s-%04d", inv.CompanyID, n+1)
	}
	if inv.Currency == "" {
		inv.Currency = "SAR"
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO invoices (id, company_id, number, amount_cents, currency, due_on, note)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		inv.ID, inv.CompanyID, inv.Number, inv.AmountCents, inv.Currency,
		nullable(inv.DueOn), inv.Note)
	if err != nil {
		return fmt.Errorf("auth: create invoice: %w", err)
	}
	return nil
}

// MarkInvoicePaid records that money arrived. It refuses a second date on the same invoice.
func (p *PG) MarkInvoicePaid(ctx context.Context, id, method string) error {
	res, err := p.db.ExecContext(ctx, `
		UPDATE invoices SET paid_on = current_date, method = $2
		 WHERE id = $1 AND paid_on IS NULL`, id, method)
	if err != nil {
		return fmt.Errorf("auth: mark invoice paid: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Either the invoice does not exist or it was already paid; both mean "not changed".
		var exists bool
		_ = p.db.QueryRowContext(ctx, `SELECT true FROM invoices WHERE id = $1`, id).Scan(&exists)
		if exists {
			return ErrAlreadyPaid
		}
		return ErrNotFound
	}
	return nil
}

// Usage counts the devices and people a company has right now.
func (p *PG) Usage(ctx context.Context, companyID string) (int, int, error) {
	var devices, users int
	if err := p.db.QueryRowContext(ctx,
		`SELECT count(*) FROM devices WHERE company_id = $1`, companyID).Scan(&devices); err != nil {
		return 0, 0, fmt.Errorf("auth: usage devices: %w", err)
	}
	if err := p.db.QueryRowContext(ctx,
		`SELECT count(*) FROM users WHERE company_id = $1`, companyID).Scan(&users); err != nil {
		return 0, 0, fmt.Errorf("auth: usage users: %w", err)
	}
	return devices, users, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

var _ Billing = (*PG)(nil)

// DeleteInvoice voids an unpaid invoice.
func (p *PG) DeleteInvoice(ctx context.Context, id string) error {
	res, err := p.db.ExecContext(ctx, `DELETE FROM invoices WHERE id = $1 AND paid_on IS NULL`, id)
	if err != nil {
		return fmt.Errorf("auth: delete invoice: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists bool
		_ = p.db.QueryRowContext(ctx, `SELECT true FROM invoices WHERE id = $1`, id).Scan(&exists)
		if exists {
			return ErrAlreadyPaid
		}
		return ErrNotFound
	}
	return nil
}

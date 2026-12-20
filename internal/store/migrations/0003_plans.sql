-- Plans, subscriptions and invoices.
--
-- A plan is what a company bought: how many vehicles, how many people, and which screens.
-- The limits live in rows, not in code, so a new plan is a row and a change of plan is an
-- update - the product can sell something it was not compiled for.
--
-- Money is recorded, not collected. There is no payment gateway here: an invoice is issued,
-- and whoever runs the operation marks it paid when the transfer arrives. That is the honest
-- shape for this market and for a product with no merchant account yet.

CREATE TABLE IF NOT EXISTS plans (
    id          text PRIMARY KEY,
    name        text NOT NULL,
    -- 0 means unlimited, which is how the top plan is expressed without a special case.
    max_devices integer NOT NULL DEFAULT 0,
    max_users   integer NOT NULL DEFAULT 0,
    features    text[] NOT NULL DEFAULT '{}',
    -- NULL means the price is not decided yet. A price invented by the software is worse
    -- than a blank cell: someone will quote it to a customer.
    price_cents integer,
    currency    text NOT NULL DEFAULT 'SAR',
    sort        integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS subscriptions (
    company_id text PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE,
    plan_id    text NOT NULL REFERENCES plans(id),
    status     text NOT NULL DEFAULT 'trial',
    started_on date NOT NULL DEFAULT current_date,
    renews_on  date,
    note       text NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS invoices (
    id           text PRIMARY KEY,
    company_id   text NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    number       text NOT NULL,
    amount_cents integer NOT NULL,
    currency     text NOT NULL DEFAULT 'SAR',
    issued_on    date NOT NULL DEFAULT current_date,
    due_on       date,
    paid_on      date,
    method       text NOT NULL DEFAULT '',
    note         text NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS invoices_company_idx ON invoices (company_id, issued_on DESC);

-- Three plans to start from. No prices: those are a commercial decision, and the column stays
-- NULL until someone decides, which the screen shows as "يحدد لاحقًا".
INSERT INTO plans (id, name, max_devices, max_users, features, sort) VALUES
    ('basic', 'الأساسية', 5, 3, '{positions,trips}', 1),
    ('pro',   'الاحترافية', 25, 10, '{positions,trips,reports,alerts}', 2),
    ('fleet', 'الأسطول', 0, 0, '{positions,trips,reports,alerts,commands,api}', 3)
ON CONFLICT (id) DO NOTHING;

-- Every company starts on the trial of the basic plan, so no company exists without a plan
-- and no screen has to answer "what happens if there is none".
INSERT INTO subscriptions (company_id, plan_id, status, note)
SELECT c.id, 'basic', 'trial', 'خطة البداية'
  FROM companies c
ON CONFLICT (company_id) DO NOTHING;

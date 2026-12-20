-- Zones the client draws, and the alerts that come out of them.
--
-- A zone belongs to a company, not to a vehicle: the same area (a depot, a district, a
-- customer site) is watched for every vehicle that matters, and the vehicle is what appears in
-- the alert. That keeps one drawing useful for a whole fleet instead of redrawing it per car.
--
-- The shape is stored as it was drawn. A circle keeps its centre and radius; a polygon keeps
-- its ring as JSON. Nothing here is projected or simplified: the map draws the same points the
-- evaluator tests, so what the client sees is what fires.

CREATE TABLE IF NOT EXISTS zones (
    id         text PRIMARY KEY,
    company_id text NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    name       text NOT NULL,
    kind       text NOT NULL CHECK (kind IN ('circle', 'polygon')),
    lat        double precision NOT NULL DEFAULT 0,
    lon        double precision NOT NULL DEFAULT 0,
    radius_m   double precision NOT NULL DEFAULT 0,
    ring       jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_by text,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS zones_company ON zones (company_id);

-- An alert is a fact that happened at a time and place, kept after the zone that caused it is
-- deleted: the zone name is copied onto the row for that reason, so the history still reads.
CREATE TABLE IF NOT EXISTS alerts (
    id         bigserial PRIMARY KEY,
    company_id text NOT NULL,
    device_id  text NOT NULL,
    kind       text NOT NULL,
    zone_id    text,
    zone_name  text,
    at         timestamptz NOT NULL,
    lat        double precision NOT NULL DEFAULT 0,
    lon        double precision NOT NULL DEFAULT 0,
    seen       boolean NOT NULL DEFAULT false
);

CREATE INDEX IF NOT EXISTS alerts_company_at ON alerts (company_id, at DESC);
CREATE INDEX IF NOT EXISTS alerts_device_at ON alerts (device_id, at DESC);

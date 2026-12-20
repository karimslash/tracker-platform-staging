-- Schema for the position store. Written as CREATE ... IF NOT EXISTS so the server can
-- bring a fresh database up on boot without a separate migration step or a tool to install.
CREATE TABLE IF NOT EXISTS devices (
    imei       text PRIMARY KEY,
    device_id  text UNIQUE,
    plate      text NOT NULL DEFAULT '',
    model      text NOT NULL DEFAULT '',
    owner      text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS positions (
    id          bigserial PRIMARY KEY,
    device_imei text NOT NULL,
    device_ref  text NOT NULL,
    protocol    text NOT NULL,
    lat         double precision NOT NULL,
    lon         double precision NOT NULL,
    speed_kmh   double precision NOT NULL DEFAULT 0,
    course      double precision NOT NULL DEFAULT 0,
    sats        integer NOT NULL DEFAULT 0,
    accuracy_m  double precision NOT NULL DEFAULT 0,
    battery     double precision NOT NULL DEFAULT 0,
    valid       boolean NOT NULL DEFAULT true,
    ignition    boolean NOT NULL DEFAULT false,
    device_ts   timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    raw         bytea
);

-- The panel's hot query is "latest positions for these devices", so the index is
-- (device, time descending) rather than time alone.
CREATE INDEX IF NOT EXISTS positions_device_ts_idx ON positions (device_ref, device_ts DESC);
CREATE INDEX IF NOT EXISTS positions_received_idx ON positions (received_at DESC);

CREATE TABLE IF NOT EXISTS events (
    id          bigserial PRIMARY KEY,
    at          timestamptz NOT NULL,
    kind        text NOT NULL,
    device_ref  text NOT NULL DEFAULT '',
    detail      text NOT NULL DEFAULT ''
);

-- Columns added after the first deployment. IF NOT EXISTS keeps this file runnable on
-- every boot, on an empty database and on one that already has data.
ALTER TABLE positions ADD COLUMN IF NOT EXISTS accuracy_m double precision NOT NULL DEFAULT 0;
ALTER TABLE positions ADD COLUMN IF NOT EXISTS battery double precision NOT NULL DEFAULT 0;

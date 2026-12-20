-- Companies, people and sessions move out of files and into the database.
--
-- Two reasons this is not cosmetic. A user list in a file cannot be edited by the person who
-- runs the operation, and a session in memory means every restart logs the whole company out.
-- The company is a first-class row here because it is what permissions are scoped to: a device
-- belongs to a company, a person belongs to a company, and the scope rule compares the two.

CREATE TABLE IF NOT EXISTS companies (
    id         text PRIMARY KEY,
    name       text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS users (
    id            text PRIMARY KEY,
    username      text NOT NULL UNIQUE,
    name          text NOT NULL DEFAULT '',
    role          text NOT NULL,
    company_id    text REFERENCES companies(id) ON DELETE SET NULL,
    group_name    text NOT NULL DEFAULT '',
    disabled      boolean NOT NULL DEFAULT false,
    salt          text NOT NULL,
    hash          text NOT NULL,
    iterations    integer NOT NULL DEFAULT 120000,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz
);

-- A client and a viewer live on an explicit list of devices. The list is a table so that
-- assigning a vehicle is a row, not a rewrite of a file.
CREATE TABLE IF NOT EXISTS user_devices (
    user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_ref text NOT NULL,
    PRIMARY KEY (user_id, device_ref)
);

-- Sessions are rows, so a restart does not sign anyone out and revoking one is a delete.
-- Only the hash of the token is stored: a database leak must not hand out live sessions.
CREATE TABLE IF NOT EXISTS sessions (
    token_hash text PRIMARY KEY,
    user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS sessions_expiry_idx ON sessions (expires_at);

-- Devices gain the columns permissions are scoped to. They default to empty, which is how a
-- device that predates this migration reads: unassigned, and therefore visible to admin only.
ALTER TABLE devices ADD COLUMN IF NOT EXISTS company_id text;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS group_name text NOT NULL DEFAULT '';
ALTER TABLE devices ADD COLUMN IF NOT EXISTS demo boolean NOT NULL DEFAULT false;

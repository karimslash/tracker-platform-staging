# Security rules for this codebase

The ingestion path accepts bytes from the public internet, from devices we do not
control. Everything below is a rule, not a preference, and each item names the test
that enforces it.

## Dependencies
The listener and the simulator import **zero third-party modules** - only the Go
standard library. That is a deliberate security decision: no supply chain to poison on
the path that faces the internet. CI still runs `govulncheck` and `gosec` on every push.

## Input validation (OWASP A03, ASVS 5.1)
- Every frame is length-checked before it is read: a declared length below the minimum
  is refused, and a frame longer than the declared length is never guessed.
- CRC-16/X.25 is verified before anything is stored. A corrupt frame is dropped, no ACK
  is sent, and the device retries.
- A position frame before a successful login is refused and the connection closed.
- An unknown IMEI is refused at login with no ACK. Silence is the answer, so a scanner
  learns nothing from us.
- Tests: `TestBadCRCIsRejected`, `TestTruncatedFrame`, `TestDeclaredLengthBeyondBufferRefused`,
  `TestUnknownIMEIIsRefusedWithoutACK`, `TestPositionBeforeLoginClosesConnection`,
  `FuzzParseFrame`, `FuzzStreamDecoder`.

## Sessions and devices (ASVS 3.x)
- A device session only exists after a valid login for a registered IMEI.
- Read deadline on every connection: a silent socket is closed, so a half-open
  connection cannot hold a goroutine forever.
- Panics inside a session are recovered and logged; one bad device cannot stop the server.

## Tenant isolation (ASVS 4.x, added with the API in phase 4)
- Every query carries the tenant id from the session, never from the request body.
- Tests will assert that tenant A cannot read, update or delete tenant B's rows by id,
  by list endpoint, or by guessing a report URL.

## Secrets
- No secret in the repository, ever. Configuration comes from the environment.
- `.gitignore` covers local data; CI fails on a committed key file.

## Rate limiting (phase 4, API) and connection limits (phase 1, listener)
- Per-IP connection cap and per-IMEI session cap, with the limit named in config.
- API: token-bucket per session and per IP on login and on write endpoints.

## What is deliberately not here yet
Password handling, 2FA and session cookies arrive with the API in phase 4. This file
will grow with them, and the phase gate for phase 4 includes a security review that
walks this document line by line.

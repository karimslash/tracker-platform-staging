# Tracker — device ingestion and fleet platform

This repository is the product, not a demo. A device connects over TCP, speaks its
protocol, and its frames are validated, acknowledged and stored. Everything else
(the API, the panel, reports, alerts) reads what the listener stored.

## What works today (phase 0 + phase 1)

- **Real TCP listener** on port 5000. One goroutine per device, read deadline,
  panic recovery, graceful shutdown on SIGINT/SIGTERM.
- **GT06 codec**: login (IMEI as eight BCD bytes), position 0x12, status 0x13,
  CRC-16/X.25 verified, ACK built and sent for every accepted frame.
- **Stream framing**: frames split across TCP writes, several frames in one write,
  garbage before the start bits, and a declared length larger than the payload
  (refused, never guessed).
- **Device registry** in JSON: an IMEI that is not registered is refused at login with
  no ACK. Adding a tracker is a line of configuration.
- **Store**: append-only JSONL (`positions.jsonl`, `events.jsonl`) behind a `Store`
  interface. Postgres lands in phase 1b without touching the listener.
- **Separate simulator binary** (`cmd/simulator`): a different process that opens a
  real TCP connection and speaks GT06 over the wire, with per-device routes, black-box
  buffering when the link drops, and a `-chaos` mode that drops the link on purpose.
- **Tests**: unit, integration over a real socket, and two fuzz targets.
- **CI**: gofmt, vet, race tests, coverage gate on the protocol layer, fuzz, govulncheck,
  gosec.

## Run it

```bash
make demo            # builds both binaries, starts the listener, runs six devices for 15s
docker compose -f deploy/docker-compose.yml up --build   # same thing, containerised
curl 127.0.0.1:18080/healthz
```

Expected: `{"ok":true,"positions":...,"accepted":...,"rejected":0,...}` and a
`data/positions.jsonl` whose lines are decoded positions, one per frame.

## Repository layout

```
cmd/listener/      the TCP server process
cmd/simulator/     a separate process that behaves like hardware
internal/protocol/ GT06 codec, stream framing, device registry
internal/server/   accept loop, session state machine, counters
internal/store/    Store interface + file store (Postgres in phase 1b)
deploy/            Dockerfile, compose, device registry
docs/              phase evidence, UX criteria, assistant design
```

## Code rules (review criteria, not decoration)

1. **One reason to change per package.** `protocol` knows bytes, `server` knows
   sessions, `store` knows persistence. Nothing else knows any of those.
2. **No abstraction without a second user.** There is exactly one interface in the
   codebase (`store.Store`) because tests and production are two users of it.
3. **Readable beats clever.** No generics gymnastics, no reflection, no hidden global
   state. A reviewer should follow any function top to bottom.
4. **Every non-obvious decision carries a comment saying why**, not what. See the CRC
   comment, the leading-zero IMEI comment, and the "no ACK for an unknown device" note.
5. **Zero third-party modules on the ingestion path.** Fewer moving parts and no supply
   chain to attack. A dependency needs a written reason in the pull request.

## Adding a device model

Add a line to `deploy/devices.json`:

```json
{"imei": "869999000000107", "plate": "…", "model": "GT06N", "owner": "customer-1"}
```

## Adding a protocol family

Phase 2 adds Teltonika Codec 8 next to GT06. The shape is fixed by design: a decoder
that turns a byte stream into `protocol.Position`, registered by name, with its own
golden frames in `testdata/`. The server never learns a protocol name.

## The map page and the read token

The map page is one static file, `internal/ingest/web/index.html`. The service serves it at
`/map` and it is also published as its own site (https://karimslash.github.io/tracker-map/),
so it opens even when the API is asleep or down. Every call goes to the API by absolute URL,
the page says plainly when the API does not answer, and it retries on a backoff.

Reading positions requires `API_TOKEN`. The page sends it as an `Authorization: Bearer`
header, never in a URL: URLs end up in logs, proxies, browser history and screenshots, and
this token is a key to real location history. The link to give someone carries it in the
fragment, which a browser never sends to a server:

```
https://karimslash.github.io/tracker-map/#token=<API_TOKEN>&device=<device id>
```

### Rotating the read token

Rotate it if a link has been pasted somewhere you do not control, shared, or photographed.

1. Generate a new one: `openssl rand -hex 16`.
2. Render dashboard, service `tracker-api`, Environment, edit `API_TOKEN`, then
   "Save, rebuild, and deploy". The service restarts with the new value.
3. Check both directions: the old token must be refused and the new one accepted.
   ```
   curl -s -o /dev/null -w '%{http_code}\n' -H 'Authorization: Bearer <old>' https://tracker-api-2dee.onrender.com/api/positions/latest
   curl -s -o /dev/null -w '%{http_code}\n' -H 'Authorization: Bearer <new>' https://tracker-api-2dee.onrender.com/api/positions/latest
   ```
   Expect `401` then `200`.
4. Hand out the new link in the fragment form above. The old link stops working the moment
   the service restarts, which is the point.

## Security

See `SECURITY.md`. Every rule there names the test that enforces it.

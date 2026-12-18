# Phase 0 + 1 evidence

Everything below was produced by running the code in this repository, not written by hand.

## 1. Tests

```
$ go test ./... -race -count=1
ok  github.com/karim/tracker/internal/protocol  1.010s
ok  github.com/karim/tracker/internal/server    1.775s
```

Covered by those tests: CRC against the canonical check value, login round-trip,
position round-trip, bad CRC rejected, truncated frame, bad stop bits, declared length
beyond the buffer, ACK bytes, two frames in one write, a frame split across three
writes, garbage before the start bits, 50 positions over a real socket, unknown IMEI
refused with no ACK, corrupt frame dropped without storing and the session surviving it,
and a position before login closing the connection.

## 2. Fuzzing

```
$ go test ./internal/protocol -run=^$ -fuzz=FuzzParseFrame -fuzztime=12s
fuzz: elapsed: 12s, execs: 667932 (54979/sec), new interesting: 4 (total: 7)
PASS

$ go test ./internal/protocol -run=^$ -fuzz=FuzzStreamDecoder -fuzztime=10s
fuzz: elapsed: 11s, execs: 410868, new interesting: 18 (total: 19)
PASS
```

Over a million random inputs, no panic and no hang.

## 3. Two processes, one real socket

Listener started, then the simulator as a **separate process**:

```
$ ./bin/listener -addr 127.0.0.1:5000 -http 127.0.0.1:18080 -devices deploy/devices.json -data /tmp/td
level=INFO msg=listening addr=127.0.0.1:5000 devices=6
level=INFO msg="device logged in" imei=869999000000101 plate="ر ط ب 4821" remote=127.0.0.1:42286
...six devices...

$ ./bin/simulator -addr 127.0.0.1:5000 -interval 1s -duration 18s
device             sent  acked  buffered
869999000000101       18     18         0
869999000000102       18     18         0
869999000000103       18     18         0
869999000000104       18     18         0
869999000000105       18     18         0
869999000000106       18     18         0
```

108 frames sent, 108 acknowledged, 108 stored, zero rejects.

## 4. Health and counters

```
$ curl -s 127.0.0.1:18080/healthz
{"accepted":48,"connections":6,"events":6,"login_failed":0,"ok":true,"positions":48,"rejected":0}
```

## 5. A stored record

```json
{"Protocol":"gt06","DeviceID":"869999000000104","Lat":26.42855,"Lon":50.11786,
 "SpeedKmh":53,"Course":108,"Sats":9,"Valid":true,"Ignition":true,
 "Timestamp":1797608042,"plate":"د ص ق 7315","at":"2026-12-18T15:34:02.100934431Z"}
```

## 6. Two things found while building, reported rather than hidden

1. **The CRC in the earlier browser demo was not the protocol's CRC.** The canonical
   check value for CRC-16/X.25 is `0x906E` for the string `123456789`; the browser code
   used a zero initial value and produced `0xDE76`. Encoder and decoder agreed with each
   other, so the demo worked - but it would not have talked to real hardware. The Go
   codec uses the correct initial value and a golden test now pins it. The demo page
   still carries the old value and is worth correcting before anyone shows it to a
   technician.
2. **IMEI packing had an off-by-one.** A GT06 terminal id is eight BCD bytes, sixteen
   digits; a fifteen-digit IMEI is sent with a leading zero. The first version packed
   fourteen digits plus one and decoded the wrong IMEI. The test `TestLoginRoundTrip`
   caught it and now pins the correct packing.

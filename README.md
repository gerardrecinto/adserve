# adserve

**Live demo, the real engine running in your browser: https://gerardrecinto.github.io/adserve/**

An ad delivery server in Go. It picks an ad per request with targeting, daily pacing and frequency caps, takes impression beacons over a binary TCP protocol, and shares caps between servers through Redis. nginx sits in front of two instances. The demo page runs the same decision code as WebAssembly.

## Run it

```bash
git clone https://github.com/gerardrecinto/adserve && cd adserve
go test -race ./...
go run ./cmd/adserver &
curl "localhost:8080/v1/ad?country=CA&device=tv&user=5"
```

```
{"campaign":1,"creative":"https://cdn.example/c/premium-na.mp4","bid_cpm":9.50}
```

Two servers, Redis and nginx, then a check that the frequency cap holds across both and that one server can die:

```bash
docker compose -f deploy/compose.yaml up -d --build
bash scripts/smoke.sh
```

```
ok: cap of 3 held across two servers behind nginx (premium served 3 of 6)
ok: 40 of 40 requests served with adserve-1 stopped
```

## How a request is decided

Campaigns are sorted by bid. The first one that passes every check wins, and the checks run cheapest first: targeting (country, device, hour), pacing (a daily budget spread over the day, 10% slack), then the frequency cap, which may hit Redis. The campaign list is an immutable snapshot behind an `atomic.Pointer`, so readers never lock and a reload cannot be seen half done. A bad reload leaves the old snapshot serving.

| Piece | Where |
|---|---|
| Decision engine | `internal/decision` |
| Targeting rules behind one interface | `internal/target` |
| Pacing | `internal/pacing` |
| Frequency caps: memory, Redis (Lua, atomic), circuit breaker | `internal/freq` |
| Redis client over `net`, RESP protocol | `internal/respclient` |
| TCP beacon server, 24 byte frame, pipelined acks | `internal/ingest` |
| HTTP, health, readiness, metrics | `internal/api`, `internal/metrics` |
| nginx, compose, systemd, Dockerfile | `deploy/` |
| Bash and Python tooling | `scripts/`, `tools/` |

## Beacon protocol

24 bytes: magic `0xAD`, version, type (impression or click), reserved, campaign id (u32), unix ms (u64), user id (u64), big endian. The server answers each frame with one byte: ACK, NAK, or BUSY when over the connection limit. A bad frame gets NAK and the connection is closed, because framing cannot be trusted after it.

## Trade-offs

| Chose | Instead of | Costs | Switch when |
|---|---|---|---|
| Fail open when Redis is down | Fail closed | A user may see an ad a few extra times | Caps are a contract, not a preference |
| Per-server pacing counters | A shared budget in Redis | Two servers can overshoot a budget by up to the slack | Budgets are billed to the impression |
| Memory store by default | Redis by default | Caps are per server and reset on restart | More than one instance serves the same users |
| Hand-written RESP client | go-redis | I own the protocol bugs | You need cluster, pub/sub or TLS |
| Fixed binary frame | Protobuf | No schema evolution without a version bump | Frames need optional fields |

## What is verified

| State | What |
|---|---|
| Ran | `go test -race ./...`; a real Redis for the client and the shared cap; the compose stack with nginx, failover and the shared cap (`scripts/smoke.sh`); load generator and benchmark; the browser demo. CI runs the same on every push. |
| Not run | The systemd unit on a real host. Redis with TLS or a cluster. A production-scale load test: the numbers in `docs/numbers.txt` come from one laptop and are relative. |
| Not here | Java, C or C++, and AI agents. See [docs/review-checklist.md](docs/review-checklist.md) for how I review generated Go. |

MIT licensed.

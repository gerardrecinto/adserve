# What I check in generated Go

Each item names the test in this repo that would fail if the code got it wrong.

| Check | Why it bites | Test |
|---|---|---|
| Shared state touched without a lock or atomic | Passes alone, corrupts under load | `TestMemoryNeverExceedsCapUnderContention`, `TestReadersDuringReload`, everything runs with `-race` |
| One goroutine per connection with no limit | A burst of clients exhausts memory | `TestConnectionLimitReturnsBusy` |
| Network reads and writes with no deadline | One stuck peer holds a goroutine forever | `TestIdleConnectionIsClosed`, `TestMalformedAndTimeout` |
| Read then write on a counter (GET, then INCR) | Two servers both pass the check | `TestRealRedisSharedCap` against a real Redis, using the Lua script |
| Lengths and types taken from the wire on trust | Huge allocation or desynced framing | `TestCodecRoundTripAndRejects`, `TestMalformedAndTimeout` |
| A bad reload replaces good config | One typo takes the service down | `TestBadInputKeepsOldSnapshot` |
| Dependency down means requests fail | Redis outage becomes an ad outage | `TestStoreFailureFailsOpenByDefault`, `TestBreakerOpensAndRecovers` |
| Wall clock inside logic | Tests that pass at noon and fail at midnight | clocks are injected (`Now`) in `freq`, `decision`, `pacing` |
| HTTP response body not read to the end | Connections are not reused and throughput collapses (this cost a load generator in another repo 3k req/s) | `cmd/loadgen` drains every body |
| Shutdown that drops work | In-flight beacons lost on deploy | `TestShutdownWaitsForConnectionsThenForcesThem`, readiness drains first |
| `_ =` on an error | Failure goes unseen | grep for `_ =` in review; each remaining one is a best-effort close or deadline set |

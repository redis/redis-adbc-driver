# Redis-style Arrow command migration: validation

Date: 2026-12-16. Driver base: `72c3c7f7`. See [intent](intent.md),
[spec](spec.md) and [plan](plan.md). Human merge review remains pending.

## Module merge audit

Module main `865face` contains `323b277`, `6ee5af2` and `946c4b2` from PR #109.
It does not contain the final pushed commit `5cdd245`. Module
[PR #110](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/110)
restores that hash-policy packaging fix and its integration evidence.
The driver fixtures use the corrected package; its Rust implementation matches
module main and its metadata advertises `hash_policy` for tagged multi-key batches.

## Environment

Two independently owned local Docker Compose projects run Redis Software
8.2.6-58 with Redis 8.8.0, TLS with hostname verification, explicit credentials,
Search, JSON and the current ARM64 Arrow module. One fixture has three shards;
the opt-in Arrow fixture has one. Both were created with `make -C go redis-up`.
Before each Software command, `software-setup.sh --exec` verified active QPF 4,
six effective Search workers, `mnp` routing, 32 connections and noeviction.
Tests use the macOS host's Docker published-port route. No performance claim
is made. Credentials, certificates and operational logs remain private.

## Checks

| Check | Result |
| --- | --- |
| `env -u REDIS_URI go test -count=1 -p 1 ./...` | Passed; integration skips expected |
| `go generate .` and `go run ./internal/cmd/genfunctions -check` | Passed |
| `go vet ./...` | Passed |
| `bash -n go/software-setup.sh`, gofmt and `git diff --check` | Passed |
| `make -C go test-software`, three shards | In progress |
| Ordinary Arrow integration selection, `-race -count=1 -p 1`, one shard | Passed (43.765 s) |
| Guarded Arrow point-read ACL/mismatch selection, `-race -count=1`, one shard | Passed (14.359 s) |
| Snapshot Arrow integration selection, `-race -count=1 -p 1`, one shard | Passed (28.768 s) |

The ordinary selection enabled Search, HASH, compute, aggregate, typed output,
STAR/fact reductions, wide projections and segment projection tests. It verified
HASH/JSON Search fixtures using the renamed write commands, exact results,
wide timestamp output and native/fallback parity. The selection was
`Test(SQLArrow|VersionedArrowProjectionIntegration|ArrowSegmentFactReduceResults)`.

The separate snapshot selection set `REDIS_SNAPSHOT_URI` to the owned one-shard
fixture, retaining `REDIS_URI` for the Software ACL helper. It enabled
`REDIS_ARROW_THREE_TEST`, `REDIS_ARROW_BATCH_TEST` and `REDIS_PACKED_HASH_TEST`.
Typed primitive buffers, packed/guarded acknowledgments, negotiated batch
limits, driver clamp/reduction handling, top-K visibility, unmanaged typed
writes and native ACL checks passed. Benchmark-only profile tests were not run.

## Issues found during validation

An existing optional live-HASH scan test selected guarded native point reads,
then required counters specific to the direct Arrow wire transport. The fixture
now explicitly marks guarded points unavailable so it tests the intended direct
scan fallback. Row, schema, page, byte, timing and wire-batch assertions remain
unchanged. The guarded-path ACL/mismatch suite passed separately.

An initial snapshot run omitted `REDIS_SNAPSHOT_URI`, skipping snapshot-only
cases. A subsequent run supplied only that URI, exposing the ACL helper's need
for `REDIS_URI` as well. The final separate snapshot run supplied both and passed
all selected tests; neither runner correction changes production behavior.

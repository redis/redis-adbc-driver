# Canonical go-redis integration

Date: 2026-12-08 America/Los_Angeles. Status: canonical dependency applied; current checks and review are tracked in PR #892.

[Upstream #4512](https://github.com/redis/go-redis/pull/4512) merged at
2026-12-08 16:08:06 UTC (08:08:06 Pacific) as `fb01e370b5085782ef778e5566a18af3175f0157`.
[Driver #892](https://github.com/redis/redis-adbc-driver/pull/892) now requires
`github.com/redis/go-redis/v9 v9.24.2-0.20261208160805-fb01e370b508`.
The temporary `replace` directive, its warning comments and unused fork sums
have been removed. `go mod tidy` also removes the now-unused indirect
`go.uber.org/atomic` dependency. No driver SQL/decoder implementation changes. The existing
`TestClusterOptionsCopiesEverySetting` regression caught two newly shared
upstream options, `DrainOnContextTimeout` and `ContextTimeoutDrainTimeout`.
Both are now copied into cluster options; defaults and assertions are unchanged.

Canonical module checksum: `h1:LIjofh92g7OLYdPwbHTGvkNFcNXVyxZPzHVIGujFFaQ=`.
Go module checksum: `h1:WU4uHLLdqUzXUfayWjyVwkWwWq0SCdXWZyJw3xh2OWs=`.
The resolved module has no replacement. The merged reader SHA-256 is
`41a7e3a208a0cc70d0f4cd18d464396766849e5fb77079ed9aa2354ed70871ab`.
The canonical merge includes additional upstream changes since the v9.24.1
benchmark base, so validation covers the full updated client. It is an exact
canonical pseudo-version containing the accepted fix, not a newly tagged release.

## Validation

Completed local checks after fixing the two option mappings:

- Full pure Go suite: all packages passed; root package 51.920 seconds.
- Focused race checks, including the option-copy regression, raw frame ownership,
  NoRetry/partial outcomes and cursor cleanup: passed, 27.696 seconds.
- `go vet ./...`, native `make build`, generated-function inventory and
  `go mod verify`: passed.
- The existing option-copy regression failed before the mapping fix and passed
  afterward (0.856 seconds). No assertion or skip was weakened.

The full live suite runs on dedicated Redis Software RAM with three primary
shards, active verified 4x QPF, six Search workers, mnp routing, 32 connections,
noeviction, TLS and RESP3. The initial old-source live run was interrupted after
the pure regression exposed the missing mappings; its owned fixture was removed
and recreated before running the corrected source. No live suites overlap.
See [PR #892](https://github.com/redis/redis-adbc-driver/pull/892) for the completed
Software result and current CI checks; raw logs stay private. The
[dependency receipt](canonical-dependency.json) records the canonical module
identity and its wider change scope relative to the benchmarked contribution.

Reproduce checks from the repository root (use a dedicated Compose project and
ports for the Software fixture):

```sh
cd go
env -u REDIS_URI go test -count=1 -p 1 ./...
env -u REDIS_URI go test -race -count=1 -p 1 \
  -run 'TestClusterOptionsCopiesEverySetting|TestManagedRaw|TestManagedStreaming|TestRawSearchReply|TestRawFrame|TestCursorCancelBoundsCleanup' .
go vet ./...
make build
go run ./internal/cmd/genfunctions -check
go mod verify
make redis-up
make test-software
```

All Go test runs disable caching and keep packages sequential. The public PR
checks identify the pushed commit and retain the CI execution inventory.

## Benchmark provenance

The [published SF 0.1 study](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/README.md)
and all earlier results remain unchanged at their actual measured source and
dependency pins. No EC2 performance rerun is claimed for this follow-up.
Historical draft/upstream-status statements in that dated archive describe the
original experiment; this record describes the later canonical integration.
Human driver review remains required before any driver merge.

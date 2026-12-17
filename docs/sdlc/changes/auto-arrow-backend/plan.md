# Implementation and verification

2026-12-17 · Base commit `4393f40c` · Requested by the repository user

- Reuse command discovery after topology and Flex selection. Close the unused
  client before opening the catalog. Keep the existing explicit Arrow checks.
- Exercise command absence, discovery refusal, cancellation and independent
  optional capability detection in unit tests.
- Open a default connection on Redis Software with verified 4x QPF, once with
  the module and once without it. Check the effective backend and fetch SQL
  results. On the module endpoint, check that scans returned Arrow IPC pages.
- Pin the native backend in the OLAP release benchmark configuration so an
  endpoint change does not invalidate its comparison label.

## Verification results

- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  passed from `go/`. Endpoint-dependent tests skipped in this run.
- `make -C go test-software` passed the selected integration tests on Redis
  Software 8.8 with verified 4x QPF. On the three-shard fixture without the
  module, auto mode returned the expected SQL rows through go-redis, and
  explicit Arrow mode refused to open.
- The one-shard fixture with Arrow module 0.0.37 returned Arrow IPC pages for
  managed, live and unmanaged SQL reads. The native override also passed.
- On Redis Software 8.8 Flex v2 with Search on disk and verified 4x QPF,
  `TestFlexAutoDetectOnFlex` and `TestFlexMode` selected go-redis when the module
  was absent. `TestDirectArrowBackend` selected the `arrowflex` package when it
  was present, including with explicit Flex and Arrow options. It fetched IPC
  pages for managed, live and unmanaged reads. Oversized managed rows and live
  HASH images returned the expected results through native HASH reads.
- The companion module's Linux arm64 Flex build and RAM/Flex packaging
  manifest test passed.
- Formatting, `git diff --check` and the OLAP preparation script's shell
  syntax check passed. No benchmark was run.

[Intent](intent.md) · [Specification](spec.md)

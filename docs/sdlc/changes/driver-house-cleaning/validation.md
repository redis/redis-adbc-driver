# Validation

2026-12-03, macOS (darwin/arm64) client, Go 1.27.2 with `GOTOOLCHAIN=auto`
(`go.mod` declares 1.27.4). See [intent](intent.md), [spec](spec.md),
[plan](plan.md).

## Static checks

| Check | Result |
|---|---|
| `gofmt -l go` (excluding `go/build/`) | no output |
| `go vet ./...` with no tags, `driverlib`, `driverlib,duckdb`, `scanprefetchoff`, `purego` | ok (rerun after every deletion) |
| `CGO_ENABLED=0 go vet ./...`; `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./...` | ok |
| `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...` | ok (after removing `internal/benchproxy`) |
| `go mod tidy -diff` | no diff (after applying tidy: `golang.org/x/sys` became indirect) |
| `deadcode -test ./...` | no output (fixpoint) |
| `go run ./internal/cmd/genfunctions -check` | ok |
| `make -C go build` (c-shared, `driverlib`) | ok |
| `make -C go adbc-cli` | ok |

Pre-existing, not caused by this change: `GOOS=windows go vet ./...` still
fails in the opt-in profile tests `flex_benchmark_profile_test.go` and
`snapshot_append_index_profile_test.go`, because `syscall.Getrusage` is
undefined on Windows (`worker_budget_profile_test.go` is already tagged
`linux || darwin`). No workflow builds or tests Windows.

## Tests

- `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  every package `ok`. The final run, after all deletions, covered root,
  `benchmarks/upstreamalloc`, `cmd/redis-adbc`, `internal/testenv` and
  `internal/tlstrust`. `deadcode -test` (also with `driverlib,duckdb`) and
  the unused-identifier pass report nothing.
- Root package with `-v`, before the profile test was deleted: 1055 passed,
  1060 skipped, 0 failed. The skips are integration and opt-in profile
  tests that need `REDIS_URI`, `REDIS_SNAPSHOT_URI` or a profile variable;
  the deleted profile test was one of them.
- `go test -count=1 -tags driverlib ./pkg/`: ok.
- Every test in the files that now hold the moved helpers ran and passed
  (none skipped): `aggregate_spill_test.go` (6), `deferred_dimension_order_test.go`
  (7), `join_star_chunks_test.go` (7), `join_stream_parallel_test.go` (12),
  `scan_prefetch_test.go` (6), `snapshot_flex_budget_test.go` (4),
  `snapshot_flex_candidates_test.go` (10), `worker_budget_test.go` (8),
  `snapshot_open_test.go` (2), `snapshot_test.go` (7).

## Not run

- Redis Software 4x QPF integration suite (`make -C go test-software`).
  The integration tests whose helpers or fixtures changed
  (`snapshot_import_legacy_integration_test.go`,
  `snapshot_operation_integration_test.go`,
  `arrow_layout_inventory_integration_test.go`,
  `snapshot_reader_format_integration_test.go`, and those that lost unused
  helpers) only compiled here. The two Docker fixtures running on this host
  belong to other checkouts and were not used.
- ADBC validation (`make -C go validate`) and the Postgres differential
  harness.
- Flex fixture runs.

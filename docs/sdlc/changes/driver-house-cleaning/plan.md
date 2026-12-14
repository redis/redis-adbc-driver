# Plan

2026-12-03; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- Dead code: `go/adopt.go`, `go/inplace.go`, `go/comment.go`, `go/exec.go`,
  `go/interval.go`, `go/join_stream_parallel.go`, `go/regex.go`,
  `go/snapshot_compaction.go`, `go/snapshot_temp.go`, `go/sql.go`,
  `go/store.go`, `go/alter.go`, `go/alter_type.go`, `go/rekey.go`,
  `go/join_spill.go`.
- Test-only helpers out of production: `go/aggregate_spill.go`,
  `go/deferred_dimension_order.go`, `go/join_star_chunks.go`,
  `go/scan_prefetch.go`, `go/snapshot_flex_budget.go`,
  `go/snapshot_flex_candidates.go`, `go/snapshot_operation.go`,
  `go/stored_nested.go`, `go/unmanaged_projection_read.go`,
  `go/worker_budget.go`, and the matching `_test.go` files.
- Snapshot flag: `go/database.go`, `go/driver.go`, `go/snapshot.go`,
  `go/hashscan.go`, `go/snapshot_import.go`, `go/snapshot_test.go`,
  `go/snapshot_open_test.go`,
  `go/snapshot_reader_format_integration_test.go`.
- Consolidation: `go/eval.go`, `go/grouping.go`, `go/join.go`,
  `go/random_functions.go`, `go/scalar.go`, `go/window.go`,
  `go/set_returning.go`, `go/string_escape.go`, `go/bind.go`,
  `go/snapshot_operation_options.go`, `go/ingest.go`, `go/live_ingest.go`,
  `go/unmanaged_replace.go`, and callers of `hasSubquery`
  (`go/inlist.go`, `go/scalar_probe.go`, `go/semijoin_shared.go`).
- Unused test helpers: several `*_integration_test.go` files,
  `go/session_tz_test.go`.
- Retired tools: `go/internal/benchproxy/` and
  `go/clickbench_execution_profile_test.go` (deleted);
  `docs/partitioned-exact-aggregates.md`,
  `benchmarks/clickbench/execution-323/report.md`.
- Retired SIMD experiment: `go/internal/intpredicate/`,
  `go/integer_simd_profile_test.go`, `go/integer_simd_prefetch_profile_test.go`
  (deleted); `go/go.mod`; `benchmarks/integer-simd/README.md`,
  `docs/gpu-execution.md`.

## Order

1. Run `deadcode -test ./...` and remove what it reports, repeating until it
   reports nothing; `go build` and `go vet` after each round.
2. Vet every build-tag combination, because `deadcode` misses `driverlib`
   files and cgo `//export` roots.
3. Run a type-checker pass for unused types, fields, constants and
   never-assigned hook variables; review each finding (interface methods
   and JSON-mirror fields stay).
4. Move test-only wrappers into tests; leave exported API alone.
5. Find duplicate function bodies, exact and with locals renamed, plus
   token-shingle similarity; consolidate the families found.
6. Remove the constant `databaseImpl.snapshots` and rerun steps 1–3.
7. Delete `internal/benchproxy` and the ClickBench execution profile test,
   then `internal/intpredicate` with its two profile tests; `go mod tidy`.
8. Run gofmt, the vet matrix, `make build`, `make adbc-cli`, the function
   inventory check and the unit-only pass.

## Remaining work

- Done: the Redis Software (4x QPF) integration suite ran on dedicated
  fixtures; see [validation](validation.md). The Cluster API snapshot tests
  were not run.
- Decide on the exclusions listed in [intent](intent.md).

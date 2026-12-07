# Plan

1. `go/execution_diagnostics_extras.go`: the options type, the stage history and the heap profiler.
2. `go/execution_diagnostics.go`: the stage change in `setPlan`, the snapshot fields, and a sampler that runs for a heap directory alone. `diagnosticsTick` is a variable so tests can shorten it.
3. Option plumbing in `database.go`, `connection.go` and `statement.go`. The diagnostics callers in `statement.go`, `partition_incremental.go`, `partitions.go` and `partition_diagnostics.go` pass the options; a slot also exists for a heap directory alone.
4. Unit and integration tests; `python/adbc_driver_redis` option names.
5. `docs/execution-diagnostics.md`; the OLAP harness (`diagnostics.py`, `isolation.py`, their tests, README).
6. Validation: gofmt, vet, unit pass, the harness tests, and the CI shard layout on a Redis Software fixture with verified 4x QPF.

# Plan

2026-12-04 (base main `c50b50a8`); see [intent](intent.md), [spec](spec.md),
[validation](validation.md).

1. Capture the request as tests before the change:
   `go/unconstrained_numeric_test.go` (option parsing and option round trips on
   the database and connection, no Redis) and
   `go/unconstrained_numeric_integration_test.go`: with `NUMERIC(38,16)` and
   `NUMERIC(38,9)`, `ExecuteSchema` equals the executed schema for the #832
   refusal cases; `1.0 / 3` rounds to scale 16 as `CAST` does; a value with more
   than 22 integer digits fails with `22003`; empty, grouped, `DISTINCT`, set
   operation, `RETURNING` and multi-parameter results; a streamed result;
   live and retained partitions read on a connection without the option;
   `GetTableSchema` of a view; the option unset keeps the #832 behavior.
2. Run the new tests on main to show they fail there.
3. Add the option to the database, connection and executor (`database.go`,
   `connection.go`, `exec.go`, new `unconstrained_numeric.go`).
4. Rewrite the top-level plans (`declareNumericResult`) at the SELECT result
   sites: `executor.execute` and the managed, snapshot, `live_hash` and
   unmanaged partition plans. Map the columns `ExecuteSchema` and
   multi-parameter results report in `statement.go` (`declareNumericColumns`),
   not in `resultShape`, which also plans inner data-modifying CTEs. Convert
   `RETURNING` rows in `fitResult` (`declareNumericRows`).
5. Record the type in partition descriptors and plan readers with it
   (`partitions.go`, `partition_live_hash.go`, `unmanaged_partitions.go`,
   `snapshot_partitions.go`).
6. Map unconstrained columns in `GetTableSchema`.
7. Document the option in [the driver reference](../../../driver-reference.md)
   and add it to the Python `DatabaseOptions`.
8. Validate: unit-only pass, `gofmt`, `go vet`, focused integration tests and the
   affected existing suites against a verified 4x QPF Redis Software fixture, the
   full Software suite where the environment allows, and ADBC validation. Record
   results in [validation](validation.md).
9. Open a PR that closes #857; ask the owner about nested fields.

# Specification: caller stops in managed SQL DML

Related: [intent](intent.md), [plan and evidence](plan.md).

## Change

`snapshotCandidateScan.verify` (`go/snapshot_candidates.go`) rechecks the
cardinality of each published row directory when a snapshot candidate scan
ends. Its pipeline error now passes through `wrapRedis`, as the scan's other
pipelines already do. A stopped caller's context error becomes CANCELLED or
TIMEOUT with `57014`. An `adbc.Error` passes through unchanged, and a native
error becomes IO (or its mapped SQLSTATE) with the prefix
"failed snapshot directory verification". `verify`'s only caller,
`nextKeys`, passes the error up unchanged, so no classification changes.

## Acceptance

`TestManagedSQLCallerStopAtEveryCommand` (`go/statement_cancel_points_test.go`,
snapshot fixture) reuses #921's `callerStopHook` and expiring-deadline context.
For a managed INSERT, UPDATE, DELETE and MERGE in turn, it stops the caller by
cancel, then by deadline, just before each Redis command of the statement on
the store and execution transport clients, until one execution completes
without reaching the stop point. Each stopped execution must fail with
CANCELLED or TIMEOUT and `57014`, succeed with the statement's affected-row
count, or report an unknown publication outcome without replay. Every attempt
must leave the expected row count and no admission pin.

Before the change, DELETE and MERGE each fail at one cancel point and one
deadline point. INSERT and UPDATE already pass after #921.

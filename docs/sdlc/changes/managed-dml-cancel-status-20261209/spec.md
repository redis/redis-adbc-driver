# Specification: CANCELLED/TIMEOUT for stopped managed SQL DML and Arrow creation

Date: 2026-12-09. Base: `a46e1fa3` (PR #921's head). Status: implemented and
locally verified. Requestor: Albert Wong. Author: Claude.
Related: [intent](intent.md), [plan and evidence](plan.md).

## Root cause

As in [PR #921](../managed-arrow-cancel-status-20261209/spec.md#root-cause),
execution clients classify a command that fails after its context is done as
the context error itself, and `wrapRedis`/`wrapErr` turn that into CANCELLED or
TIMEOUT with `57014`. The sweep found two more returns that passed the error on
without that wrapping:

| Helper (file) | Command | Reached by |
|-|-|-|
| `snapshotCandidateScan.verify` (`snapshot_candidates.go`) | ZCARD pipeline that checks the row directory of each published segment the scan merged, once the merge is exhausted | UPDATE, DELETE and MERGE, while matching the rows to change |
| `registerSnapshotTemp` (`snapshot_temp.go`) | SADD of the temporary schema to the snapshot registry, including the private metadata copy-on-write its key resolution runs (HGETALL, a metadata pipeline and three metadata FCALLs) | Arrow ingestion that creates the connection's temporary table, through `ensureTempSchema`; SQL `CREATE TEMP TABLE` takes the same return |

No stop point in the swept INSERT, Arrow `create`, `create_append` or temporary
append leaked; those paths already wrapped every return the sweep reached.

## Contract

- A caller cancel or deadline that stops one of the swept statements fails it
  with CANCELLED or TIMEOUT and SQLSTATE `57014`, wherever it lands, and leaves
  its target as it was.
- An unknown publication outcome keeps `snapshot publication outcome is unknown`
  (IO), and the target is then either unchanged or fully changed. `wrapRedis`
  returns existing `adbc.Error` values unchanged, so no 40001 conflict or
  indeterminate diagnostic is replaced.
- A stop that arrives after the outcome is durable may still return success.
- Nothing is retried or replayed; private work is aborted as before.

## Implementation boundaries

Wrap the two returns with `wrapRedis`, each with a short context message. Other
Redis errors from those commands become IO ADBC errors that keep the native
message text. No caller of either helper inspects the native error type.

## Regression design

`go/statement_cancel_points_test.go` factors PR #921's loop into
`sweepCallerStops`. For a statement case it makes a fresh statement on a
dedicated connection, reads the target's state, and runs `ExecuteUpdate` with a
pre-created execution transport. On run *k* the test hook stops the caller
(cancel, then a deadline that expires at that command) just before the
statement's *k*-th Redis command or pipeline, counting only commands on
contexts derived from that caller, until a run completes without reaching its
point. Each stopped run must return CANCELLED/TIMEOUT with `57014` and leave the
state unchanged, return an unknown-outcome IO error with the state unchanged or
done, or succeed with the done state. No admission pin may remain. On a leak the
hook reports the stopped command and its stack.

- `TestManagedArrowCallerStopAtEveryCommand`: PR #921's append and replace
  cases, now on the shared loop.
- `TestManagedArrowCreateCallerStopAtEveryCommand`: `create` and
  `create_append` into a new table (dropped after each run that created it),
  and temporary `create` and `append`, whose state is read through the
  statement's own connection.
- `TestManagedDMLCallerStopAtEveryCommand`: INSERT, UPDATE, DELETE and MERGE on
  a managed table with an identity column. Compaction drains between runs
  (never during one), so DELETE's per-run setup INSERT stays below the
  segment admission limit.

## Measurable checks

The new cases fail before the fix and pass after it, and the refactored append
and replace sweep still fails at PR #921's stop points with that PR's fixes
reverted. The sweeps and the four CI snapshot shards pass under `-race` on a
verified 4x QPF Redis Software fixture, along with gofmt and go vet.

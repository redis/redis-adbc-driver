# Intent: map caller cancel and deadline in managed ALTER and prepared operations

Date: 2026-12-09. Base: `56a224d2` (main after PR #923). Status: implemented
and locally verified. Requestor: repository user. Author: Claude.
Related: [specification](spec.md), [plan and evidence](plan.md), and the
preceding changes, [managed Arrow cancel status](../managed-arrow-cancel-status-20261209/intent.md)
(PR #921) and [managed DML and Arrow creation cancel status](../managed-dml-cancel-status-20261209/intent.md)
(PR #923).

## Problem

PRs #921 and #923 made a caller cancel or deadline fail managed Arrow
ingestion (`append`, `replace`, `create`, `create_append`, temporary `create`
and `append`) and SQL DML with CANCELLED or TIMEOUT and SQLSTATE `57014`,
instead of a bare Go `context.Canceled` or `context.DeadlineExceeded`. Their
shared sweep, `sweepCallerStops`, did not cover the other managed write paths:
temporary `create_append` and `replace`, `ALTER TABLE`, and prepared snapshot
operations (`adbc.redis.operation_action`).

Swept with the same hook on main, two of those still return a bare
`context canceled` or `context deadline exceeded`:

- every managed `ALTER TABLE` variant tried: definition-only, a conversion that
  replaces the layout, and a rekeying `RENAME TO`;
- `resume` of a prepared snapshot operation.

Each is a caller that returns, unwrapped, the error of a metadata command
whose key resolution (the snapshot key hook's private metadata copy) was
stopped. The documented contract ([cancelling a statement](../../../driver-reference.md#cancelling-a-statement),
[error handling](../../../driver-reference.md#error-handling)) requires
CANCELLED or TIMEOUT with `57014`.

## Desired outcome

Every caller cancel or deadline that stops one of the swept statements at any
of its Redis commands fails with CANCELLED/TIMEOUT and `57014` and leaves its
target unchanged, or succeeds if the outcome was already durable, or reports
an unknown publication outcome without replay. The deterministic sweep covers
temporary `create_append` and `replace`, the three ALTER variants and
prepare/status/resume/abort, and stays in the suite.

## Constraints and exclusions

No change to outcome resolution, retries, replay, aborts, takeover failure or
pin release, and no new server functions or storage format. Only the two
callers change. Not swept: live and unmanaged writes, `ALTER TABLE ... RENAME
COLUMN` and other ALTER actions with their own code paths, SQL `CREATE
TEMPORARY TABLE`, `CREATE INDEX`, and the package-level
`PrepareCopyHashes`/`ResumeOperation` APIs (they share the fixed sites but
were not swept).

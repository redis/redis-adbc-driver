# Intent: map caller cancel and deadline in managed SQL DML and Arrow creation

Date: 2026-12-09. Base: `a46e1fa3` (PR #921's head, on `634a5d5f`). Status:
implemented and locally verified. Requestor: Albert Wong. Author: Claude.
Related: [specification](spec.md), [plan and evidence](plan.md), and the
preceding change, [managed Arrow cancel status](../managed-arrow-cancel-status-20261209/intent.md)
(PR #921).

## Problem

PR #921 fixed a CI flake in `TestManagedStatementTimeoutArrow`: a caller cancel
or deadline that stopped a managed Arrow append or replace at certain Redis
commands reached `ExecuteUpdate` as a bare `context.Canceled` or
`context.DeadlineExceeded`. Its deterministic sweep,
`TestManagedArrowCallerStopAtEveryCommand`, covered only append and replace.
That change's follow-up noted that managed SQL DML and the other managed Arrow
modes share some of those helpers but run their own paths, which were not
swept and might have other unwrapped returns.

The documented contract ([cancelling a statement](../../../driver-reference.md#cancelling-a-statement),
[error handling](../../../driver-reference.md#error-handling) and the
[statement-timeout specification](../issue-546-statement-timeout/spec.md))
requires CANCELLED or TIMEOUT with SQLSTATE `57014` for a cancelled context
or a passed Go deadline.

## Desired outcome

Every caller cancel or deadline that stops one of these statements at any of
its Redis commands fails it with CANCELLED/TIMEOUT and `57014` and leaves its
target unchanged, or succeeds if the outcome was already durable:

- SQL `INSERT`, `UPDATE`, `DELETE` and `MERGE` on a managed table;
- managed Arrow `create` and `create_append` into a new table;
- Arrow ingestion into the connection's temporary table
  (`adbc.ingest.temporary`), created or appended to.

The deterministic sweep covers these statements and stays in the suite.

## Constraints and exclusions

- Keep `adbc.Error` values unchanged, in particular 40001 conflicts and
  `snapshot publication outcome is unknown`.
- Never retry or replay input or uncertain mutations. Do not weaken existing
  assertions or add skips.
- No change to storage format, fences, leases, admission or publication
  protocol, and no new server functions.
- `awaitFlexIndexGCCycle` keeps its own bare return; its unit test asserts it.
- Unmanaged, live and Flex-mode statements, connection Close and temporary-schema
  cleanup are not swept here.

## Success

The new sweep cases fail before the fix (UPDATE, DELETE, MERGE and temporary
create) and pass after it. The sweeps pass repeatedly under `-race` on a
verified 4x QPF Software fixture, the CI snapshot shards pass under `-race`,
and gofmt and go vet are clean. Maintainer review remains outstanding; agent
checks are not human approval.

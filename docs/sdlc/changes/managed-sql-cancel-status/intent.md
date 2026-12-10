# Intent: map caller cancel and deadline in managed SQL DML

Date: 2026-12-09. Base: `fb79bf96`. Status: implemented and locally verified.
Requestor: repository user. Author: Claude.
Related: [specification](spec.md), [plan and evidence](plan.md).

## Problem

[The managed Arrow cancellation fix](../managed-arrow-cancel-status-20261209/intent.md)
(#921) wrapped the managed snapshot helpers that let a caller cancel or
deadline reach `ExecuteUpdate` as a bare context error during a managed Arrow
append or replace. Its follow-ups name SQL DML (`INSERT`/`UPDATE`/`DELETE`/
`MERGE`) as sharing some of those helpers without having been swept.

Swept with the same hook, managed `DELETE` and `MERGE` still return a bare
`context canceled` or `context deadline exceeded` when the caller stops at
one of their commands: the directory recheck that ends a snapshot candidate
scan (`snapshotCandidateScan.verify`) returns its pipeline error unwrapped.
The documented contract requires CANCELLED or TIMEOUT with SQLSTATE `57014`.

## Desired outcome

Every caller cancel or deadline that stops a managed INSERT, UPDATE, DELETE or
MERGE at any of its Redis commands fails with CANCELLED/TIMEOUT and `57014`,
or succeeds if the outcome was already durable. A deterministic regression
test covers all four statements and stays in the suite.

## Constraints and exclusions

No change to outcome resolution, retries, replay, aborts or pin release.
Not swept: the other managed Arrow modes (`create`, `create_append`, temporary
targets), ALTER, prepared operations, live and unmanaged writes.

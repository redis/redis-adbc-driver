# Intent: map caller cancel and deadline in managed Arrow ingestion

Date: 2026-12-09. Base: `634a5d5f`. Status: implemented and locally verified.
Requestor: Albert Wong. Author: Claude.
Related: [specification](spec.md), [plan and evidence](plan.md).

## Problem

`TestManagedStatementTimeoutArrow` (`go/statement_timeout_test.go`) failed
intermittently on the `linux-arm64-software-cluster-snapshots-0` CI job (step
"Atomic statement snapshot regressions", `-race`), on two PRs with different
bases on 2026-12-09:

- run 48401905930: `caller_cancel` failed with `context canceled` and
  `caller_deadline` with `context deadline exceeded`;
- run 48421757888, attempt 1: `caller_cancel` failed with `context canceled`.

Both failed at line 222, `!isStatus(err, tc.want)`. `ExecuteUpdate` returned
the bare context error, not an ADBC error with `StatusCancelled` or
`StatusTimeout`. The test cancels the caller 50 ms after `ExecuteUpdate`
starts. On a slow runner that point can fall inside private workspace staging
or publication instead of the slow producer's `Next`. The test file has not
changed since #675, so the test exposed a timing-dependent driver defect, not
a test change.

The documented contract ([cancelling a statement](../../../driver-reference.md#cancelling-a-statement),
[error handling](../../../driver-reference.md#error-handling) and the
[statement-timeout specification](../issue-546-statement-timeout/spec.md))
requires CANCELLED or TIMEOUT with SQLSTATE `57014` for a cancelled context
or a passed Go deadline.

## Desired outcome

Every caller cancel or deadline that stops a managed Arrow append or replace at
any of its Redis commands fails with CANCELLED/TIMEOUT and `57014`, or succeeds
if the outcome was already durable. A focused, deterministic regression case
captures the race and stays in the suite.

## Constraints and exclusions

- Keep indeterminate-outcome diagnostics: an unknown publication outcome
  stays an IO error and is never replaced.
- Never replay input or uncertain mutations. Do not weaken the existing
  assertion or add a skip.
- No change to storage format, fences, leases, admission or publication
  protocol, and no new server functions.
- SQL DML shares the fixed helpers and benefits from them, but this change does
  not sweep SQL statements. Unmanaged and live ingestion are not in scope; they
  have their own `cancelled(ctx)` checks.

## Success

The new regression fails before the fix at 6 append and 11 replace stop
points (cancel and deadline), and passes after it. The statement-timeout tests
pass repeatedly under `-race` on a verified 4x QPF Software fixture, as do the
affected CI snapshot shards, gofmt and go vet. Maintainer review remains
outstanding; agent checks are not human approval.

# Local integer OR integration plan

Date: 2026-12-13. Requestor: Albert Wong. Status: implemented; validation in [plan](plan.md).
Sources: PR head `99a8e7cb` and main `9337cb70` (via `9b2f434a`).
PR: [#1077](https://github.com/redis/redis-adbc-driver/pull/1077).

1. Merge main and retain both sets of fields, metrics and planner branches.
2. Append the V12 probe and update its matching reply position.
3. Add independent capability/truncation tests and verify factored bounds with V12 capability enabled.
4. Run focused tests, the unit-only suite, go vet and diff checks; record results here.

The first push encountered concurrent PR-branch update `c18a3965` (mixed WHERE arms from PR #1082). Merge it without rewriting history; retain V12 at index 25 and append V13 at index 26. Add independent V12/V13/drop presence and truncation coverage.

## Evidence

- Focused tests: `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -C go -count=1 -p 1 -run 'Test(BindArrowLocalIntegerOR|ArrowModule|ArrowMultiJoinFactoredIntegerBounds)' .` passed.
- Final unit-only suite: `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -C go -count=1 -p 1 ./...` passed across all packages (root package 53.624s). `go vet -C go ./...` and `git diff --check` passed.
- Regression control: restoring the original V12 reply index made six new capability subtests fail; the corrected mapping was restored before final validation.
- An earlier unit pass overlapped the second main merge and reported a transient missing-method vet error; the final suite uses the complete merged tree.
- After integrating `c18a3965`, the same full unit-only suite passed across all packages (root package 50.619s); vet and diff checks passed.
- Live V12/V13 integration and historical benchmark timings were not rerun.

## Review

Checked lifecycle/ownership, capability routing and scope against REVIEW.md. This merge preserves existing storage and cleanup behavior; focused tests cover the conflicting planner and capability boundaries. Agent review is not maintainer approval.

See [intent](intent.md) and [spec](spec.md).

## Final main integration

While validation ran, main advanced to `172daeda` with additional native range,
cohort and cache work. Merge that revision, retain all metrics and add a shared
capability binder behind the existing wrappers. Preserve main's probe ordering
through decimal cohort and append V12/V13 at indexes 27/28. Refuse combined
range/disjunction native payloads before dispatch.

Focused `Test(BindArrow|ArrowModule|ArrowMultiJoinFactoredIntegerBounds)` passed.
Final full unit suite passed across all packages (root package 48.846s).
`go vet -C go ./...` and diff checks passed on this complete tree.
GitHub reported MERGEABLE/CLEAN after push. Live Software/module suites remain
unrun in this local unit-only validation.

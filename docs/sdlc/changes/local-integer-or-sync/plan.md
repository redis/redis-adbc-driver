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

## Follow-up: DATE membership integration

Requestor: Albert Wong ("fix again"). Main advanced to `c25f336c` with V10
DATE membership and independent decimal-cohort detection. Preserve all DATE
binder entry points and capability gates in the shared binder; preserve main's
probe indexes and append V12/V13 at 28/29. Extend the name-based independence
matrix to all 256 combinations of eight optional commands and reply lengths
21 through 30. Retain fallback for combined DATE and OR/mixed native payloads.

Validation passed: focused `Test(BindArrow|ArrowModule|ArrowMultiJoinFactoredIntegerBounds)`;
`env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -C go -count=1 -p 1 ./...`
(all packages; root 49.242s); `go vet -C go ./...`; and diff checks.
Live Software/module tests and benchmark timings are outside this local rerun.

Main then advanced to `5241cc3d` with ranked-rollup reuse and benchmark evidence.
Resolve the two metric-list conflicts by retaining every counter; no benchmark
is rerun or relabeled. Python AST parsing and diff checks pass. The full unit
suite passed across all packages on the final combined tree (root 48.939s),
and `go vet -C go ./...` passed.

## Follow-up: projected membership integration

Requestor: Albert Wong ("fix again"). Main advanced to `a5e6939d` with projected
membership and bounded materialized rank windows. Resolve capability-probe
conflicts by preserving main's group-key command at index 28 and appending
V12/V13 at indexes 29/30. Preserve every independent hook response, including
DATE and decimal cohort. Extend the independence matrix to 512 combinations
of nine optional commands and reply lengths 21 through 31.

Validation passed: focused `Test(BindArrow|ArrowModule|ArrowMultiJoinFactoredIntegerBounds)`;
`env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -C go -count=1 -p 1 ./...`
(all packages; root 49.492s); `go vet -C go ./...`; and diff checks.
Live Software/module tests and benchmark timings are not rerun.

Main advanced again during validation to `c3155609`, adding checked third-key
joins and historical full-query evidence. Resolve only the overlapping metric
lists while retaining every counter and leaving historical evidence unchanged.
Python AST parsing and diff checks pass. The final full unit-only suite passed
across all packages (root 48.897s), and `go vet -C go ./...` passed.

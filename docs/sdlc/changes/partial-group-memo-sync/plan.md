# Implementation and verification

- Merge main and resolve the shared-state and projected-rollup conflicts.
- Move memo creation and metrics into `mergeArrowFixedGroupStates`, passing the
  execution context from both callers.
- Retain the existing memo regressions and add a direct unfinalized AVG-state
  regression with unequal partial counts across released batches. Check exact
  sum, count and metrics with memo disabled and enabled.
- Run the unit-only suite, vet, formatting and diff checks. Integration and
  external Arrow-module tests require Redis Software with verified active 4x
  QPF; unit-only skips do not establish server compatibility.

See the [intent](intent.md) and [spec](spec.md). Validation on December 13, 2026, with main merged through `e09a419a`:

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed all
  packages; Redis-dependent integration tests skipped without an endpoint.
- Focused memo, retained-count and rollup unit checks: passed; the new
  `TestFixedPartialGroupMemoRollupAverageStates` also passed independently.
- `cd go && go vet ./...`: passed.
- Changed Go files: clean `gofmt -l`; `git diff --check`: passed.
- Redis Software / external Arrow-module integration and benchmarks were not
  rerun locally. Existing PR benchmark results remain historical evidence.

Self-review checked both shared-merger callers, exact partial counts/sums,
metrics, tuple ownership and unchanged default-off admission. This is not
maintainer approval.

## Repeat synchronization

The user requested another repair after main advanced. Merged main through
`9337cb70`, resolving the metrics conflict by retaining both join-plan cleanup
counters and the partial-group memo counter. The memo counter now has its own
field declaration to avoid modifying main's existing group-memo declaration.
The full unit-only suite and vet passed on that merge (Redis endpoints unset).

Also merged main through `3d79c4b9` and then `2d187cce` as concurrent PRs landed.
Focused memo/retained-count/rollup/compact-full-join checks and vet passed through
`3d79c4b9`; final focused checks additionally cover integer-range binding/merging
and the independent capability-probe regression. No Redis integration or
benchmark rerun is claimed by this synchronization.

Final focused tests and `go vet ./...` passed with `2d187cce` merged.
Formatting and diff checks passed. Redis-dependent tests remain unverified
locally; the default-off tuple cache contract is unchanged.

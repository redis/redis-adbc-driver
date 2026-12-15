# Plan and validation

1. Merge main `d639d9fc` into PR head `5d05778b`.
2. Preserve all probes and append V18 after typed HASH and exact DISTINCT.
3. Expand independent capability and truncated-reply regressions.
4. Run focused capability/binder tests, the unit-only suite, vet and diff checks.
5. Push the merge to the existing PR branch without force; leave merge review
   to maintainers.

Validation on 2026-12-15:

- Focused Arrow module capability and native membership predicate tests passed
  (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 -run
  'Test(ArrowModule|ArrowNativeGroup|BindArrowNativeGroup)' .` from `go/`).
- All unit-only packages passed with `env -u REDIS_URI -u REDIS_SNAPSHOT_URI
  go test -count=1 -p 1 ./...` (root package 51.470 seconds).
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go vet ./...` passed.
- Changed Go files have clean formatting; `git diff --check origin/main` passed.
  Checking the entire incoming main merge against the old PR parent also reports
  whitespace inside main's historical benchmark patch artifacts; those artifacts
  are preserved unchanged.
- Self-review checked both conflict parents, all capability offsets/prerequisites,
  and the automatically merged metric and client declarations. Human review
  remains pending.

Redis Software/external Arrow integration and benchmarks
are outside this merge-only repair. Unit-suite Redis skips do not establish
server compatibility; the PR's benchmark records retain their measured sources.

See [intent](intent.md) and [spec](spec.md).


## Concurrent main update

Main advanced to `947d110c` (PR #1163) during the first push. Merge that revision
as well, preserving its wide HASH, typed insert, conditional insert and top-K
capabilities at indices 38–41 and appending V18 at index 42. Extend the shared
regression to all 128 availability combinations of the seven tail capabilities,
including truncation at each tail position. Extend the typed HASH/DISTINCT/V18
regression through all 43 optional reply lengths. Repeat unit-only tests and vet
on this final combined tree before pushing.

Final combined-tree validation passed: all unit-only packages (root 49.617 s),
`go vet ./...`, formatting and `git diff --check origin/main`. Redis endpoint
variables were unset. Review confirmed all seven tail probes have unique reply
positions; no live integration or benchmark was rerun.

## Fastest-profile follow-up

Verified that both grouped membership gates already use the fastest statement
context via `arrowProfileOptimization`; no production dispatch change is needed.
Extend profile override coverage to both gates and change the external V18
regression to use neither opt-in, keeping the disabled control, exact results,
activation counters and empty-RHS case. Document automatic selection in the
public option reference and profile specification.

Follow-up validation on 2026-12-15: focused profile override and native membership
predicate tests passed; `go vet ./...`, formatting and whitespace checks passed.
`TestArrowNativeGroupMembershipLive` skipped because the external V18 fixture was
not configured. Its automatic-activation assertions are updated but no new live
activation or performance result is claimed. The full unit suite passed on the
preceding repair; this follow-up changes tests and documentation only.

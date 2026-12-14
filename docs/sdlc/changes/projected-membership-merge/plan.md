# Plan and evidence

See [intent](intent.md) and [spec](spec.md). Status: local validation passed; human review pending.

1. Merge main into the PR branch, retaining both capability sets.
2. Add name-based independent-presence and truncated-reply regression coverage
   in `go/arrow_module_capabilities_test.go`.
3. Format changed Go files and run capability tests plus the unit-only suite.
4. Push the merge to the existing PR branch; do not merge the PR.

Validation on 2026-12-13 (macOS, this checkout):

- `cd go && env -u REDIS_URI go test -count=1 -p 1 -run 'TestArrowModule' .`: passed.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed;
  root package completed in 52.020 seconds. Redis-dependent integration tests
  were skipped with REDIS_URI unset; the opt-in GROUPKEYS live test was not run.
- `cd go && env -u REDIS_URI go vet ./...`: passed.
- Changed Go files formatted with `gofmt`; `git diff --cached --check`: passed.

Review: inspected the resolved probe ordering and client fields against both
parents. This is agent verification, not human approval. No new benchmark runs
or live Redis Software/Arrow execution are claimed by this fix.


## Second merge update, 2026-12-13

Main `9b2f434a` introduced the join-plan cleanup probe at position 24.
Resolve the new conflict by retaining cleanup there and moving GROUPKEYS to
position 25. Extend the name-based matrix to all 16 presence combinations and
27 reply lengths, and preserve the cleanup regression with its positive-join
capabilities explicitly advertised.

Second validation: focused `TestArrowModule` tests passed (0.858 s); the full
`env -u REDIS_URI go test -count=1 -p 1 ./...` suite passed (root 56.778 s),
followed by a successful `env -u REDIS_URI go vet ./...`. Redis-dependent tests
were skipped; no live Redis Software/Arrow rerun was performed. Changed Go
files were formatted and `git diff --cached --check` passed.


While this follow-up was validating, main advanced to `2d187cced` and merged
integer-range capability negotiation. A further merge preserves main's integer
range at position 24 and cleanup at position 25; GROUPKEYS moves to position
26. Keep upstream's range/projection regression and expand the independent
matrix to 32 combinations across reply lengths 0 through 27. The preceding full
unit-only pass applies to `fde7dee9`; the final negotiation merge is checked
with the focused capability tests and `go vet` again.

Final negotiation merge validation: `TestArrowModule` passed (0.815 s),
`go vet ./...` passed, and staged diff whitespace checks passed.


## Further main synchronization, 2026-12-13

Main `ce49c7fa448357aee9db0723b670f162490882a9` adds decimal-cohort
negotiation at position 26. Preserve that command and its segment-reduce
prerequisite; append GROUPKEYS at position 27. Expand the independent probe
matrix to 64 presence combinations and reply lengths 0 through 28, retaining
all earlier regression coverage. Only `go/database.go` conflicted in this merge.

Validation passed: focused capability tests (final rerun 0.795 s),
`go vet ./...`, formatting and staged whitespace checks. Historical full unit-only passes above retain their
actual revisions. No live Redis Software/Arrow tests or benchmarks are claimed.

Before pushing, also merged main `172daeda20803b47b1abd11564d781a6830235a8`.
This additional merge contains only the upstream benchmark report and evidence
JSON, merges cleanly, and changes no source or tests. Prior capability/vet
validation therefore still applies; staged whitespace checks passed again.


## DATE-set merge update, 2026-12-13

Main `c25f336cd` merged DATE-set capability discovery at position 27. Preserve
that command, its projection prerequisite and both upstream DATE regressions;
append GROUPKEYS at position 28. Keep the complete independence regression,
expanded to 128 combinations across reply lengths 0 through 29, with diagnostics
for DATE detection as well as the other capabilities.

Validation passed: focused capability tests (0.861 s), `go vet ./...`,
formatting and staged whitespace checks. No live Redis Software/Arrow tests
were rerun.


Before pushing, merged main `5241cc3ddbe4178ac485a29b16c46b3af74405a6`
without conflicts, including ranked-membership/rollup code and upstream evidence.
Final combined validation: `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`
passed (root 49.727 s), followed by a successful `env -u REDIS_URI go vet ./...`.
Redis-dependent integration tests were skipped with REDIS_URI unset, including
the opt-in GROUPKEYS live test. Staged whitespace checks passed.

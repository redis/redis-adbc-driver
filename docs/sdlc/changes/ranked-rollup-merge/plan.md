# Plan and evidence

Date: 2026-12-13. Status: locally validated.
See [intent](intent.md) and [spec](spec.md).

1. Fetch PR head and main; reproduce the metrics conflict (confirmed).
2. Merge main, retain both metric groups and inspect automatic merges (done).
3. Run focused and unit-only tests, vet and syntax checks; record results below.
4. Commit and push to the existing PR branch; leave review and merge to maintainers.

The repair changes metrics conflict resolution only. No Software fixture or
benchmark rerun is required for this merge repair. Live native tests require
Redis Software with verified 4x QPF and retained Arrow projections.

Main advanced to `ce49c7fa` during validation. The second merge conflicted in
`go/arrow_segment_table_join.go`: retained the shared rollup-state capture,
main's partial-group memo flag and its context-aware merge call. The initial
package run overlapped this second merge and failed on temporary conflict
markers after the root package passed; its outcome is superseded by the
combined-tree rerun below.

## Combined-tree validation (`ce49c7fa` merge)

- Focused ranked membership, non-NULL rollup, prefix rollup, partial-group memo,
  capability and cleanup tests: passed (native fixture cases skipped).
- `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  passed all packages. Redis/native integration cases skipped without fixtures.
- `cd go && go vet ./...`: passed.
- `git diff --check` and staged diff check: passed; conflict files gofmt formatted.
- Benchmark harness Python AST parse: passed.
- Review passes: conflict resolutions retain both metric groups, shared exact
  state capture, context/cancellation, memo activation and native cleanup paths.
  No ownership or command capability protocol was changed by this repair.

No live Software compatibility or new benchmark performance claim is made.

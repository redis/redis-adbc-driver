# Plan and evidence

Date: 2026-12-13. Status: locally validated. Public CI pending push.
See [intent](intent.md) and [spec](spec.md).

1. Reproduce merge conflict: merging main into PR head conflicts in
   `go/database.go` and `go/direct_client.go` (confirmed).
2. Retain main's probe order, append V11 and retain both client flags.
3. Extend `go/arrow_module_capabilities_test.go` with independent V11 and
   positive-join advertisements, partial positive support, projection dependency,
   and truncated reply coverage.
4. Run focused binder, grouping and capability tests, then unit-only packages and
   vet. Unit-only integration skips do not establish native Software compatibility.
5. Commit and push to the existing PR branch; leave merge/review to maintainers.

No new Software fixture or benchmark is needed for this capability merge.
Historical PR benchmark evidence remains historical.

## Local validation

- Focused capability, integer-range binder and prefix-group tests: passed.
- `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  passed all packages. Native/Redis integration cases skip without their fixtures;
  the V11 live case was not run.
- `cd go && go vet ./...`: passed.
- `git diff --check`: passed; changed Go files formatted with gofmt.

Main advanced during validation. A second merge through `e09a419a` retained
both integer-range and candidate-key-count metrics in Go and the benchmark harness.
Unit-only packages and vet were rerun on that combined tree.
No live native benchmark or Software compatibility claim is made.

A third main merge through `9b2f434a` added the join-cleanup DROP advertisement.
It retains its own reply at index 25 after V11 at index 24. Its name-based test
was retained and updated for the combined probe tail. Focused capability,
integer-range and join cleanup tests plus vet were rerun after this merge;
the full package run above applies to the preceding `e09a419a` merge.

Final main merge through `3d79c4b9` retains outer-fact fixed-sum metrics beside
integer-range metrics. Focused Arrow capability, range, compact full-join and
outer-fact tests plus vet were rerun; benchmark Python syntax also passed.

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

# Plan and evidence

Date: 2026-12-14. Source and attribution: [intent](intent.md).
Status: local verification passed. PR: https://github.com/redis/redis-adbc-driver/pull/1123.
Contract: [spec](spec.md).

1. Reproduce the CI build failure with the focused ratio test selection.
2. Add local ratio-specific fixtures and update all five references.
3. Run the focused tests, unit-only suite, formatting and all CI vet variants.
4. Review the diff and push the correction to the existing PR branch.

Before the fix, `env -u REDIS_URI go test -count=1 -p 1 -run
'TestPositional(Standalone)?DecimalRatio' .` in `go/` failed with five undefined
references to `positionalDecimalOrderInputs` and `positionalDecimalOrderFixture`,
matching the PR's failed CI build and vet logs.

After the fix, all checks passed from `go/`:

- Focused command above: all four ratio tests passed (0.836 s).
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  all packages passed; root package took 50.512 s. Redis integration tests skip
  without their endpoints; this is unit-only evidence.
- `go vet ./...`, `go vet -tags driverlib ./pkg` and
  `go vet -tags driverlib,duckdb ./pkg`: passed.
- `gofmt -l .`: empty; `git diff --check`: passed.

Review: the diff adds only test helpers, updates their callers and records this
correction. Input cardinality, schema, ordering and existing assertions are
preserved. No production evaluator, server protocol, ownership or ACL behavior
changes. This agent review is not human approval. Redis integration and new
performance measurements were not run for this test-only fix.

# Plan and evidence

1. Merge main into the PR branch and retain both metric additions.
2. Check Python syntax, Go formatting and vet; run unit and focused Software tests.
3. Push the merge commit to the existing PR branch; leave merging to maintainers.

Validation on 2026-12-13:

- Python AST parse of `benchmarks/olap-release/isolation.py`: passed.
- `git diff --check` and `gofmt -l` on PR Go files: passed.
- `cd go && go vet ./...`: passed.
- Focused singleton binder, integer-range and capability tests: passed.
- `make -C go redis-up`: passed on a dedicated Software 8.8.0 three-shard
  fixture; setup verified active 4x QPF and effective Search workers/routing.
- Focused `make -C go test-software`: passed, including native operation
  without Arrow and the merged anti-join binder tests. External
  `TestArrowProjectedSingletonCrossGroup` skipped because the Arrow module
  is unavailable. No new Arrow end-to-end or timing claim is made.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed.

Review: conflict resolution inspected against both parent versions. Both metric
fields, JSON keys and Python inventory entries are retained. Human review pending.

See [intent](intent.md) and [spec](spec.md).

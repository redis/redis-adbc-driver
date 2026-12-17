# Validation

See [intent](intent.md), [spec](spec.md), and [plan](plan.md).

Validated on 2026-12-16 in the current driver worktree:

- `cd go && env -u REDIS_URI go test -count=1 -race -run 'TestArrowModuleLimits|TestArrowInsertBatchNegotiation|TestDiagnostics' .`: passed.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed across all packages;
  root package completed in 49.673s. Live integration cases are skipped without
  REDIS_URI, as expected for this unit-only pass.
- `gofmt -l` on all four changed Go files: empty output.
- `git diff --check`: passed.
- Relative documentation link targets in changed docs and change records exist.

Tests exercise the actual source-insert discovery path through mocked Redis hooks,
final diagnostics JSON, changed values, zero postings memory, range/type failures,
missing fields, discovery refusal, invalid admission metadata, concurrent sampling,
metrics-only mode, privacy and unchanged rows/bytes/request counts.

Tests use mocked Redis command hooks and local diagnostics files.
No live Redis Software run or performance claim is implied by unit-only evidence.
No human review decision or release is recorded.

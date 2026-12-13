# Verification plan

- Check both gates against independent counts and sums on Redis Software
  with verified active 4× QPF, including one nullable parent key.
- Verify the bound counter and decoded row reduction.
- Compare canonical Q72 on dedicated Arm64 EC2 and record both date roles
  when the plan uses their projection bounds.

[Intent](intent.md) · [Specification](spec.md)

## PR #997 merge repair (2026-12-13)

Merged main at `0cf5b0086` and resolved the benchmark metrics conflict by
retaining dimension bounds alongside range, date-sideways and cross-key
counters. No query behavior was changed by the conflict resolution.

- Python AST parsing and an assertion that all five snowflake counters remain:
  passed.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 -run
  'TestSnowflake|TestSQLSnowflake|TestSQLParallelSnowflake' -v .`: passed;
  six Redis/Arrow integration cases skipped, including the exact bounds case.
- `cd go && env -u REDIS_URI go vet ./...`: passed.
- `make -C go redis-up`: blocked because the local Docker daemon is unavailable;
  active 4x QPF could not be verified and no server-backed tests were run.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed across all
  packages; server-dependent integration tests were not enabled.

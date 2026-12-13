# Verification plan

- Compare exact aggregate results with the execution gate off and on, using a
  Redis Software fixture with verified active 4× QPF. Cover signed bounds, NULLs,
  duplicate keys, and the difference between text with and without a trailing
  space.
- Compare an output that reads the known literal and an output that reads an
  additional dimension field. Confirm the latter keeps the ordinary build.
- Test dedicated Arm64 EC2 canonical Q72 with the same projection profile
  in both phases. Record exact results, changed read counters and latency.

[Intent](intent.md) · [Specification](spec.md)

## PR #1003 merge repair — 2026-12-13

Merged `main` at `0cf5b0086` into the PR head `0e1d8cc4a`. Resolved the
metrics-list conflicts by retaining both the projected key counters and the
prepared-cap/date-sideways/cross-key counters from `main`. The existing join
caps and fallback paths remain in place.

Validation after resolution:

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed. Redis and
  external Arrow module integration cases were skipped without an endpoint;
  this run is unit-only evidence.
- `cd go && env -u REDIS_URI go vet ./...` passed.
- `python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`
  passed: 200 tests, 3 skips.
- Python AST parsing, preservation of both conflicting metrics sets, Go
  formatting, and `git diff --check` passed. No live Redis tests or benchmarks
  were rerun for this merge-only repair.

`main` advanced during the repair. Follow-up merges through `ce9dd46a8`
also retain the dimension-bound and projected-prefix metrics. GitHub reported
the resulting PR mergeable at `d50318a7`. The final Go and Python checks below
were repeated after these merges; an intermediate Go run overlapped a merge
and failed on an inconsistent compiler input, so it was discarded and rerun.

Final revision: the full unit-only Go command and `go vet ./...` both passed.
The analytical harness again passed all 200 tests with 3 skips. Python syntax,
metric preservation and whitespace checks passed. Live integration tests and
benchmarks were not rerun.

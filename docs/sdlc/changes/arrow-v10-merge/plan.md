# Plan and verification

1. Merge main into PR #1061 and retain both capability fields and probes.
2. Append DATE after the positive commands and update its reply guard.
3. Extend name-based capability regression coverage, format Go files, and run focused tests, unit-only tests and vet.

See [intent](intent.md) and [spec](spec.md). Validation (2026-12-13):

- `env -u REDIS_URI go test -count=1 -p 1 ./...`: passed across all packages on the initial merge with main `d3bac6d3`; Redis-dependent tests skipped as expected.
- Main then advanced to `e2c5447b` (native AVG rollup); merged cleanly. Focused capability, DATE binder, projected-rollup and positive-partial tests passed on the combined tree: `env -u REDIS_URI go test -count=1 -p 1 -run 'TestArrowModule|TestArrowMultiwayDateSetBinding|TestProjectedRollup|TestMergePositiveJoinPartial' .`.
- `go vet ./...`, `gofmt` on changed Go files, and `git diff --check`: passed.
- Local review: retained positive join positions 22/23 and appended DATE at 24; all eight command-presence combinations and reply lengths 21–25 covered. No human approval recorded.

 Redis and external Arrow tests require a verified Redis Software fixture with 4x QPF; no live-server or benchmark result is claimed by this merge repair.

Final main synchronization: merged `ec0b17f2` after candidate-key-count metrics
landed. Preserved both metric lists in the benchmark harness. The complete
unit-only command and `go vet ./...` passed again on this combined tree;
`ast.parse` also accepted the benchmark script. GitHub reported MERGEABLE after
push; fresh CI was in progress. External Redis/Arrow integration skips remain.

Follow-up synchronization requested by the user on 2026-12-13: main
`9b2f434a` introduced optional join-plan DROP at reply position 24. Retained its
cleanup implementation and capability tests, moved DATE to position 25, and
extended the independent capability matrix to all 16 presence combinations and
reply lengths 21–26. Validation: `env -u REDIS_URI go test -count=1 -p 1 ./...` and
`go vet ./...` passed on the merge with `9b2f434a`. Redis-dependent tests skipped
without a fixture. Python AST parsing of the benchmark script and diff whitespace
checks passed. Local review confirmed cleanup and DATE each use their own reply;
human review remains pending.

Also merged main `3d79c4b9` after it advanced during validation. Retained the
outer-fact fixed-sum metric and placed DATE metrics at the end of the benchmark
metric tuple to avoid competing with new join metric insertions. Python syntax
and whitespace checks passed; focused Go regression/vet results follow.

Main advanced again to `2d187cce` with native integer ranges. Preserved its
planner route, binder wrapper, capability positions and regressions. DATE now
uses position 26; the presence matrix covers all 32 combinations. Combined
DATE/range native programs fall back because their joint protocol is unverified.
The final combined tree is being validated with the complete unit-only suite
and vet.

Final validation at `b4cceb87`: `env -u REDIS_URI go test -count=1 -p 1 ./...`
and `go vet ./...` both passed. Redis/Arrow fixture-dependent tests skipped;
no live-server compatibility result is claimed. An intermediate focused run
encountered merge markers while the next main merge was being resolved; the
final complete run supersedes that interrupted-tree result. GitHub reported
MERGEABLE after push. No human approval or merge was performed.

Final capability-tail synchronization includes main `172daeda2`: decimal cohort
retains position 26, DATE uses position 27. The name-based matrix also checks
decimal cohort independently (64 combinations, reply lengths 21–28).

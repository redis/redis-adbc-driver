# Validation evidence

Driver base `9f6f1bb0`, macOS ARM64, 2026-12-12.

- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 -run '^TestArrowJoinConditionalSum' .`
  passed. The live Software test skips without its explicit opt-in.
- Existing `TestArrowJoinConditionalRevenueFallback` continues to demonstrate
  V5 refusal of the original Q14 CASE. The new binding test admits V6 in both
  build orientations and checks the two exact scale-four numeric reductions,
  prefix guard, and emitted `when` field. The denominator has no guard.
- Negative cases cover absent text projection, AVG, MIN, other/missing/NULL
  ELSE, decimal-typed ELSE zero, nonprefix/underscore/NOT LIKE, multiple WHEN
  branches and nested CASE.
- Full unit-only Go tests across all packages passed (main package 48.768 s),
  followed by `go vet ./...`. After adding conservative CASE kind/scale
  admission and explicit ESCAPE/narrow-integer regressions, the focused
  binding/fallback tests passed again. The full final pass is running.
- Live integration and benchmark evidence remain pending and are not
  established by these local skips.

The live fixture is `TestArrowJoinConditionalSumResults`, gated by
`REDIS_ARROW_JOIN_CONDITIONAL_EXTERNAL_TEST=1` and `REDIS_URI`. It requires a
V6 module on verified Redis Software with active 4x QPF. It creates and cleans
up its two dedicated test tables. It compares the conditional-sum flag OFF/ON
for duplicate dimension keys, negative revenue, selected numeric NULL, false
and UNKNOWN predicates with NULL measures, empty input and BIGINT overflow.
An unselected overflowing product must return zero through a confirmed module
plan; a selected overflowing product must remain an out-of-range SQL error.

See [intent](intent.md), [specification](spec.md) and [plan](plan.md).

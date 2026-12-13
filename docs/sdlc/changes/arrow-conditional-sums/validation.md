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
- Final production source `22311f0e`: `env -u REDIS_URI -u REDIS_SNAPSHOT_URI
  go test -count=1 -p 1 ./...` passed across all packages (main package
  48.694 s), followed by a successful `go vet ./...`. This includes the
  conservative CASE kind/scale admission and explicit ESCAPE/narrow-integer
  regressions. External tests skip without their specific environments.
- `git diff --check` passed.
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

## Self-review before live validation

The change discovers a new command rather than sending new fields to an old
module. Non-table and multiway aggregate binders always pass the new feature
as disabled, so their protocols retain their previous serialized fields.
V6 is selected only when a guarded reduction exists. Existing field projection
checks still require the physical text column and all numeric inputs under
the pinned generation. CASE branch kind/scale changes are conservatively
refused; the original THEN numeric operations retain their width checks.
No storage, ownership, ACL, cancellation, cleanup or transport retry code is
changed. Unsupported shapes continue through the existing SQL evaluator.
The remaining material verification is the paired module's live behavior and
independently validated real-query performance, not established by self-review.

## First live fixture findings

The first Software pass exposed a module package-routing omission for V6;
the native library advertised the command while the Software proxy rejected
it. That package metadata is corrected in the paired module change. The raw
failed pass remains evidence and is not a performance result.

The same pass correctly reported selected BIGINT multiplication overflow as
ADBC InvalidData, SQLSTATE `22003`, with message `integer overflow`. The new
test had incorrectly required the wording `out of range`. Its assertion now
checks the structured ADBC status and numeric-range SQLSTATE, for flag OFF
and ON alike. This test-only correction does not change runtime behavior or
accept arbitrary errors. Live reruns remain pending after package correction.

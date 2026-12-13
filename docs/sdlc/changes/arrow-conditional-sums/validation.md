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
- Live integration and benchmark evidence were pending at this local stage;
  completed dedicated evidence is linked below.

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
accept arbitrary errors. Live reruns passed after package correction; completed evidence follows.

## Completed dedicated EC2 validation

The [source-pinned report](https://github.com/Redislabs-Solution-Architects/apachearrow-module/blob/7c8dd71c2d760d924d6f71ca17b99ae929dacec2/docs/performance/results/conditional-parallel-ec2-2026-12-12/REPORT.md) retains 47 successful selected-query/control records and 752 recorded
full-fetch engine validations across two task-exclusive VMs. Both VMs and their
attached resources were deleted and verified. The initial missing V6 proxy route
and its failed Q14 record remain visible, followed by the corrected package.

The original Q14 query improves 257.666→7.913 ms (32.56×) in the same-fixture
OFF/ON/ON/OFF control on module `0b8b3ba` and driver `2dd165b6`. Every case
validates all four engines, preserves SQL/data/binary identities and records
module joins versus HASH fallback. This is SF 0.1, not a complete-suite claim.

Final integrated driver `68ddc5dc` and module `95bbc51f` pass the dedicated
V6 edge fixture on both final query fixtures and all selected TPCDS/SSB checks.
Full merged driver unit tests pass across all packages (main 48.966 s), the
independent ten-case V6/ANTI capability regression passes, and go vet passes.
The capability test ensures the two optional command replies cannot share
an index after concurrent main changes. Older/short replies still fall back.

The module's separately measured cost scheduler improves original DS55 latency
8.05% in its same-fixture control; the report retains all twelve native controls
and the cold 64-key +9.37% regression. These are separate from the Q14 result.

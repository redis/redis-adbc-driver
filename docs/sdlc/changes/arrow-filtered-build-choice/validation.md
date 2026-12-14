# Validation evidence

Local validation on macOS ARM64, 2026-12-12, from driver base `3ee7a1eb`.

- Restoring the previous grouped-window-only selection condition causes
  `go test -count=1 -p 1 -run '^TestArrowSegmentTableJoinChoosesFilteredBuild$' .`
  to fail for `scalar` and `grouped`: build 0 is chosen instead of build 1.
  The new condition passes these cases, while preserving disabled pruning,
  unfiltered raw-size choice and LEFT direction. All cases verify probe/build
  key orientation.
- `env -u REDIS_URI go test -count=1 -p 1 -run '^TestArrow(SegmentTableJoin|SegmentJoinFeedsRunningWindow|ProjectedMultiJoin|SixWayPlanKeepsCountryMatchAndFactProbe)' .`
  passed. External Redis tests skip without their explicit opt-in/environment;
  this establishes planner behavior, not live Redis compatibility.
- `go vet ./...` passed.
- `git diff --check` passed.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  passed for all packages; the main package completed in 52.293 s. The same
  external-environment skip limitations apply.
- Dedicated Redis Software/EC2 integration and benchmark evidence will be
  recorded separately after completion.

Self-review found no new storage, ownership, ACL, protocol or lifecycle changes.
The helper preserves the existing raw row/page build limits, binding fallback,
strictly-smaller comparison, exact predicates and LEFT direction. Both binders
construct new plan values; neither mutates the SQL plan or projection. The
cost comparison uses existing immutable, validated page summaries. Missing or
invalid summaries retain the conservative raw-size estimate. Module runtime
refusals still follow the existing fallback path. No speedup is claimed by
these local checks.

See [intent](intent.md), [specification](spec.md) and [plan](plan.md).

## TPC-H Q14 coverage boundary

Q14's original aggregate includes
`CASE WHEN p_type LIKE 'PROMO%' THEN l_extendedprice*(1-l_discount) ELSE 0 END`.
This is outside V5's current conditional-expression contract, which supports
string equality/inequality indicators with literal `THEN 1 ELSE 0` branches.
The fixed-point binder accepts the denominator's decimal product, but refuses
the numerator's CASE even when every referenced column is projected.

Separately, the current TPC-H performance profile in
`benchmarks/olap-release/ec2/runner.py` projects only `p_partkey,p_name:text`
from `part`; it omits `p_type`. Enabling a module capability cannot substitute
for its missing source column. Both coverage gaps need resolving before Q14
can use a segment join; the new build-orientation selection cannot do so.

`TestArrowJoinConditionalRevenueFallback` preserves this explicit boundary
for both join orientations. Its positive control binds a supported indicator
with projected `p_type`; removing that column refuses the same control.
The focused expression-binding, fallback-boundary and page-predicate tests
passed locally with `-count=1 -p 1`. This is coverage diagnosis, not a new
runtime optimization or a claim that V5 handles arbitrary conditional sums.
A multiplication-mask rewrite would alter NULL handling and eager expression
errors, so this change deliberately retains the existing correct fallback.

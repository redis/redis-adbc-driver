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

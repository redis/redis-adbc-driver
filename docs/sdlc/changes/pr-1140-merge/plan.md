# Plan and evidence

Merged main without rewriting branch history; combined independent metrics, capability probes, tests and prepare paths. Validation: `env -u REDIS_URI go test -count=1 -p 1 . -run 'TestArrowModule|Test.*Third'` passed; Redis-dependent cases skip with no endpoint. `git diff --check` passed. Software integration and benchmarks were not rerun. See [intent](intent.md) and [spec](spec.md).

2026-12-14 follow-up after main advanced to `3c54e11e`: retain both V16
build-bitmap and V17 checked-third prepare/refusal paths; append V17 after V16
at reply position 36. Expand the capability regression across independent
V16/V17 presence, projection availability and reply truncation at 34–36.
Validation command: `env -u REDIS_URI go test -count=1 -p 1 . -run 'TestArrowModule|Test.*Third|Test.*BuildBitmap|Test.*JoinedExists'`.
No new Software integration run or performance claim.

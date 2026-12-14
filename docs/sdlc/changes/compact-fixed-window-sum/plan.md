# Verification plan

- Check signed widening, exact preservation of already emitted prefixes,
  stable group output, NULL group keys, and NULL sums.
- Compare independent outputs and selection counters with the gate on and off
  against Redis Software with verified active 4× QPF.
- Compare canonical Q51 at the same input and revision pair on dedicated Arm64.
  Record group counts, warm allocations, and full-fetch latency.

[Intent](intent.md) · [Specification](spec.md)

## PR #1000 merge repair — 2026-12-13

Merged `main` at `0cf5b008` into the original implementation at `1920e4a7`
to resolve [PR #1000](https://github.com/redis/redis-adbc-driver/pull/1000)'s
metrics-map conflict. Retained all three compact fixed-window counters and
all three ordered-prefix counters. No query or wire behavior changed in the
conflict resolution.

Validation on the combined tree:

- `git diff --cached --check` and repository Go formatting checks passed.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed across
  all packages; Redis-dependent integration cases skipped without `REDIS_URI`.
- Redis Software integration tests were not rerun: the local Docker daemon is
  unavailable, so active 4× QPF could not be established or verified. Prior PR
  checks passed on the original head; they are not merged-tree evidence.

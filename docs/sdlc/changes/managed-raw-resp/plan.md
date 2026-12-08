# Plan

Started 2026-12-07; implementation and all validation completed 2026-12-08 UTC.
Status: complete, pending human maintainer review. See [intent](intent.md),
[spec](spec.md), [validation](validation.md) and
[PR #882](https://github.com/redis/redis-adbc-driver/pull/882).

1. Implement the managed raw decoder and cursor selection in Go; add differential
   scalar, ownership, attribute, malformed reply, warning and no-replay tests.
2. Independently review protocol and cursor lifecycle. Resolve PR #879 conflicts
   separately, retaining its frozen historical results, then integrate that base.
3. Run pure Go tests, focused race/fuzz checks, build/vet/function inventory and
   the serial live Software suite after effective 4x QPF verification.
4. In parallel, prepare three owned EC2 hosts under current company creation-tag
   policy and run one SF 0.1 baseline suite per host. Reuse loaded fixtures for the
   pinned changed revision and validate all four products and all query outputs.
5. Collect and audit results, compare allocation/CPU evidence where available,
   document measured outcomes in the performance README, and retain scripts.
6. Review publication privacy and source provenance, publish to GitHub, terminate
   owned AWS resources and remove the local Software fixture. Record validation,
   review limitations and cleanup evidence before marking the PR ready.

All six steps are complete. Final evidence, independent reviews and cleanup are
recorded in validation.md; the PR remains unmerged for human maintainer review.
The first raw-frame allocation regression and intermediate retention limit remain
visible in the study; final memory savings are not described as a suite speedup.

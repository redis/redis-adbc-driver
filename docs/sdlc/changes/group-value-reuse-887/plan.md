# Plan

Started 2026-12-07 America/Los_Angeles (2026-12-08 UTC). Status: implementation and
native/profile/memory validation, documentation and cleanup complete. Human review is outstanding.
See [intent](intent.md), [spec](spec.md) and
[#887](https://github.com/redis/redis-adbc-driver/issues/887).

1. Add combiner-owned scratch and a shared evaluation loop without changing the
   ownership behavior of generic consumers or the group-key/evaluator contract.
2. Add focused differential/ownership/error/flush/cancellation coverage and an
   allocation benchmark for low/high cardinality, zero/multiple expressions and
   NULL keys. Run pure tests, race checks, vet, build and function inventory.
3. Independently review semantics and worker ownership. Run focused live tests
   only after `make -C go redis-up` verifies effective Software 4x QPF. Freeze and
   push the candidate source before changed timing.
4. In parallel, reverify current company creation-tag policy; provision three
   owned EC2 hosts and run the baseline. Collect all four products' validated
   outputs and three-repeat Q1/Q9/Q4/Q76 profiles with fixed runtime harness.
5. Reuse loaded fixtures for the changed revision, rerun all 134 queries on all
   products, collect source/QPF proofs and repeated attribution profiles, then
   run offline integrity/privacy/link checks. Keep all negative results.
6. After final SSB timing/export, run the frozen-source full Software correctness
   suite in a separate fixture on that idle host. No fixture is shared by live
   suites concurrently; no measured query overlaps correctness-test activity.
7. Publish scripts/results, update the performance README and records, perform
   independent final reviews, and terminate owned instances/security group/root
   volumes. Keep private logs/profiles and record actual cleanup/cost evidence.
   Human maintainer review remains required before any merge.

See [validation](validation.md) and [PR #890](https://github.com/redis/redis-adbc-driver/pull/890).

# Plan

Started 2026-12-07 America/Los_Angeles (2026-12-08 UTC). Status: experimental
implementation, all benchmark/correctness checks, data review, publication
checks and cleanup complete. Human review, upstream acceptance and removal of
the temporary replacement remain outstanding; driver #892 stays draft.
See [intent](intent.md), [specification](spec.md) and
[#888](https://github.com/redis/redis-adbc-driver/issues/888).

1. Inspect current official upstream releases/source and existing reports. Reproduce
   actual TCP allocation behavior for released streaming versus whole-frame APIs.
2. In parallel, reverify current company AWS creation-tag policy, provision three
   owned hosts, and run the frozen main pre-upgrade baseline on all four products.
3. Implement and independently review a supported bounded optimization. If a
   transparent upstream fix is necessary, preserve its public API, reproduce
   against current source and contribute it upstream. If its unmerged commit
   cannot resolve under the canonical module, benchmark an explicitly labeled temporary exact replacement
   in a draft driver PR, then remove it after upstream acceptance before making
   the driver PR ready. Do not retain a permanent fork or unsafe borrowed values.
4. Extend transport tests/benchmarks over narrow/wide 10,000-row pages, oversized
   frames and multiple pages; validate exact prior-value ownership and all failure
   and cancellation paths. Run focused race, pure Go, vet/build and live tests on
   a dedicated Software fixture after make redis-up verifies effective 4x QPF.
5. Freeze/push a v9.24.1-only control and the reviewed implementation separately.
   Reuse loaded EC2 fixtures and exact runtime harness for all three native suites
   at both pins. Keep the original v9.24.0 pass separate. Capture repeated
   Q1/Q9/Q4/Q76 attribution profiles and fresh-process memory controls with exact
   typed result matching. Keep same-host operations serial and independent hosts
   concurrent; preserve all regressions and rejected attempts.
6. After SSB timings/export finish, run the frozen-source full Software correctness
   suite on a separate three-shard fixture. Collect complete proofs, raw logs and
   profiles privately before terminating any required hosts.
7. Publish scripts/results and updated README, run independent evidence/privacy/link
   checks, verify cleanup/cost receipts, and submit reviewable PRs. Human maintainer
   review, including any upstream prerequisite, remains outstanding before merge.

See [validation](validation.md), [driver PR #892](https://github.com/redis/redis-adbc-driver/pull/892),
and [upstream PR #4512](https://github.com/redis/go-redis/pull/4512).

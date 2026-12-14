# Specification

Date: 2026-12-13. Requestor: albert.wong. Author: Codex.
PR: [#1096](https://github.com/redis/redis-adbc-driver/pull/1096).
Source: PR `b050406b054776fae3173deb396193462c17a27f`; main
`c0f75b494` (abbreviated). Status: implemented; no human review recorded.

Retain both metric families in `arrow_hash_scan.go`. In
`arrow_segment_table_join.go`, keep the typed SUM branch and the compact shared
decimal branch as separate guarded paths. Typed SUM requires a single integer
group key and HAVING; compact shared decimal groups require two keys and no
HAVING. Preserve main's rollup group-limit handling. Neither path may bypass
reply validation, budget fallback, cancellation or prepared-handle cleanup.

Acceptance: clean merge, focused exact/nullable/overflow/budget tests, full unit
suite, vet and available Software HAVING coverage. Native Arrow integration
requires an external module and must be reported as skipped if absent.

See [intent](intent.md) and [plan and evidence](plan.md).

# Intent

Date: 2026-12-13. Requestor: albert.wong. Author: Codex.
PR: [#1096](https://github.com/redis/redis-adbc-driver/pull/1096).
Source: PR `b050406b054776fae3173deb396193462c17a27f`; main
`c0f75b494` (abbreviated). Status: implemented; no human review recorded.

Restore PR mergeability after compact shared decimal groups and weighted average
rollups landed on main. Preserve the opt-in typed SUM/HAVING behavior and both
sets of metrics. No benchmark rerun or new performance claim is requested.

See [spec](spec.md) and [plan and evidence](plan.md).

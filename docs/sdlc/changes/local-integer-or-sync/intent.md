# Local integer OR integration intent

Date: 2026-12-13. Requestor: Albert Wong. Status: implemented; validation in [plan](plan.md).
Sources: PR head `99a8e7cb` and main `9337cb70` (via `9b2f434a`).
PR: [#1077](https://github.com/redis/redis-adbc-driver/pull/1077).

Resolve conflicts with main so the opt-in V12 grouped join can coexist with factored integer demand, positive joins and acknowledged plan cleanup. Preserve existing capability detection, metrics and planner fallback. No benchmark rerun or new performance claim is included.

See [spec](spec.md) and [plan](plan.md).

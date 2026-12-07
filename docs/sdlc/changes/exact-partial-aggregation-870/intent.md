# Intent

2026-12-07. Requestor: Albert Wong. Author: Codex. Status: implemented and measured;
maintainer review pending in [PR #873](https://github.com/redis/redis-adbc-driver/pull/873).
Base: `77feea5a`; measured driver baseline: `4a641e2f`; changed driver: `4a0b6be5`.

Implement [#870](https://github.com/redis/redis-adbc-driver/issues/870): reduce
per-row serialization/allocation in exact grouped aggregates, then run all SSB,
TPC-H and TPC-DS queries at SF 0.1 on dedicated AWS EC2 Redis Software with
verified active 4x QPF. Retain complete-result validation, scripts, raw timings,
source provenance and honest before/after comparisons on GitHub.

See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

Do not change HASH transport (#871), snapshot semantics, TLS, SQL exactness or
validator tolerances. Do not test SF 1/SF 10. Keep operational artifacts private.

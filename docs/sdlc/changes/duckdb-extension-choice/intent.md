# Choosing between redis_adbc and adbc_scanner

Date: 2026-12-08. Source: `b627263` (main after PR #894). Requestor: Albert
Wong. Author: Claude Code. Status: implemented; human review pending.
Related: [redis-adbc-duckdb#29](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/pull/29),
which adds the same comparison to the extension's README.
[Specification](spec.md), [plan](plan.md), [validation](validation.md).

Two DuckDB extensions use this driver: the standalone `redis_adbc` extension,
which embeds it, and Query.Farm's `adbc_scanner`, which loads it at runtime.
Readers found the documentation confusing about which is which. The DuckDB
guide interleaved `redis_adbc` registry status with `adbc_scanner` CI notes
before its first example, and the reference called `redis_adbc_scan` "the
scanner", the word other pages use for `adbc_scanner`.

Desired outcome: the DuckDB guide opens with one comparison of the two, then
gives each its own section; other pages that mention both use the same terms and
link to that comparison.

Out of scope: behavior and tests; the guide's SQL examples; `redis_adbc`
features not yet released (bound parameters land with the extension release
after v0.0.34-1); historical change records.

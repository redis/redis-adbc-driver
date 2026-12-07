# Intent

Requested 2026-12-07 (UTC) by the user ("work on github issues 758+"). Base: main `4a641e2f`. Issue: [#760](https://github.com/redis/redis-adbc-driver/issues/760). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **One plan per file.** The [execution diagnostics](../../../execution-diagnostics.md) file is replaced atomically and holds only the latest plan. A query that changes plan or runs several sub-plans (CTEs, unions, subqueries) loses its earlier stages. Local "stage-recording" builds were used on 2026-11-29 and 2026-11-30 to see which stage read which tables.
- **No heap profiles.** A local build that wrote a Go heap profile every 10 s named the allocation sites behind the TPC-DS SF1 Q14, Q23 and Q72 client OOMs on 2026-11-30.
- **Patched builds.** Rebuilding them each time is slow, and results from a patched build are harder to trust and reproduce.

Outcome wanted, from #760:
- An opt-in stage history: each plan stage's snapshot kept in the diagnostics file, as a bounded list.
- Opt-in heap profiling: a directory for pprof heap profiles written at a fixed interval, with a bounded file count.
- Both off by default and documented. Neither may write SQL text or values beyond what diagnostics already record.
- Done when the OLAP harness can turn both on for one query without a rebuild, and tests cover the bounds and the default-off behavior.

Decision:
- **Driver options, not an environment variable.** `adbc.redis.execution_diagnostics_stages` and `adbc.redis.execution_heap_profile_dir` are statement, connection and database options, with the precedence of `adbc.redis.execution_diagnostics_file`. A statement can turn them on for one query; DuckDB's `ATTACH` reaches them as database options. An environment variable would apply to the whole process and could not be scoped to one query.
- **The recipe is now in the repo.** The issue leaves open whether to keep a documented debug-build recipe instead. Options make the debug build unnecessary.

Scope: the driver's diagnostics sampler and options, the OLAP harness's opt-in and public sanitization, and documentation. The diagnostics format stays version 1: the new fields appear only when the aids are on. Default behavior is unchanged.

# Intent

December 10, 2026. Requestor Albert Wong. Author Codex. Base commit `f6de2204`.

Make the benchmark SQL planner consume Arrow row pages from the Apache Arrow
Redis module. Keep the native transport available for Redis Software databases
without the module. Apply the scan transport to managed, live, and unmanaged
HASH tables. Validate SSB, TPC-H, and TPC-DS on separate EC2 hosts and record
module use alongside the independent result validation.

## Direct backend and scan performance

December 10, 2026. Requestor Albert Wong. Author Codex. Base commit `40940ada`.

Provide a database-wide Arrow backend that owns its Redis connections for
managed, live, and unmanaged tables. Keep the native backend available for
servers without the Arrow module. Reduce time spent waiting for HASH replies
and materializing IPC inputs. Preserve the existing SQL and storage semantics.

See [specification](spec.md) and [implementation plan](plan.md).

## Benchmark query coverage

December 10, 2026. Requestor Albert Wong. Author Codex. Base commit `bd6875ee`.

Reduce payload reads for selective star joins and push shared CTE year filters
through UNION ALL. Extend opt-in Arrow compute to fixed-point scalar and grouped
aggregation. Measure which unchanged SF 0.1 queries use the new command.

## Grouped aggregation and cohort performance

December 10, 2026. Requestor Albert Wong. Author Codex. Base commit `262c0c47`.

Preserve grouped module execution for TPC-H Q1 while reducing time spent
enumerating keys, issuing requests, and evaluating fixed-point expressions.
Reduce wire batches for the fused TPC-DS Q9 scan. Compare both queries at SF
0.1 against the previous Arrow run and the native backend.

## Star and snowflake pushdown

December 11, 2026. Requestor Albert Wong. Author Codex. Base commit `91e18711`.

Reduce the rows sent from managed fact scans in TPC-DS and SSB. Reuse the
SQL planner's filtered dimensions and return mergeable partial states for
eligible star aggregates.

# Intent

Requested 2026-12-04 by the session coordinating the EC2 Flex runs, for [#809](https://github.com/redis/redis-adbc-driver/issues/809): find out whether the driver's end-of-load indexed-row-ID proof stops the first disk GC cycle from compacting large Flex indexes and, if it does, fix that without losing the exact, warning-free proof. Base: main `17573a06`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

[#805](../ec2-flex-suites/validation.md#compaction-gate-refusals) found TPC-H `lineitem` (6,001,215 rows) and TPC-DS `inventory` (11,745,000) uncompacted after their SF1 loads on Redis Software Flex:
- each had one disk GC cycle, at about the end of its load, that merged nothing;
- no later cycle ran, because nothing wrote to the tables afterwards;
- the harness [compaction gate](../../../../benchmarks/olap-release/README.md#flex-index-compaction-gate) refused them, and they were timed only after rows were rewritten outside the driver.

Before publishing a new managed index, the driver runs one exact count over every row ID. On these uncompacted indexes that query takes 20–46 s. #809 asked whether that query's snapshot overlapped the cycle.

Outcome wanted:
- Name the cause or rule it out, with measurements.
- If the driver is the cause: a fix where a fresh SF1 load passes the compaction gate with no outside writes, the proof stays exact and warning-free, and tests cover the change.
- Upstream Search behavior goes to the Search team, not to this repository.

Scope:
- Flex only (`search_on_bigstore`). RAM Search indexes have no disk GC.
- Publication of fresh private managed outputs. Retained-operation recovery, unmanaged and live tables are unchanged.
- No change to the proof query, FCALL, RESP3, the readiness checks or fallbacks.

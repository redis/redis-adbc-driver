# Batch correlated scalar aggregates over inner joins

Albert Wong requested this performance work on 2026-12-13. The driver baseline is `34701123`.

TPC-H Q2 computes each part's minimum supply cost across a join of parts, suppliers, nations, and regions. The full scale factor 0.1 run measured 398.55 ms on Redis and 23.53 ms on PostgreSQL. Redis fetched 9,953 HASH rows across 311 pages in the recorded execution.

Extend the driver's existing correlated scalar probe so one grouped inner join can answer a batch of outer keys. Preserve the query's original correlation, decimal results, ties, and NULL behavior.

[Specification](spec.md) · [Verification plan](plan.md)

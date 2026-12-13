# Push disjoint join alternatives into Arrow

Albert Wong requested this work on 2026-12-13. The driver baseline is `34701123`.

TPC-H Q7 selects shipments between two countries in either direction. The cross-relation OR prevents projected table-join reduction, so the driver fetches and joins qualifying inputs before grouping. The scale factor 0.1 benchmark measured 338.90 ms on Redis and 51.96 ms on PostgreSQL.

Allow both alternatives to use the existing projected table-join operator when their grouped outputs are provably disjoint.

[Specification](spec.md) · [Verification plan](plan.md)

# Batch filtered existence checks before grouping

Albert Wong requested this change on 2026-12-13. The driver baseline is `34701123`.

TPC-H Q4 counts orders by priority if a line for that order satisfies a date comparison. The scale factor 0.1 benchmark fetched 27,591 HASH rows over 118 pages and took 220.73 ms on Redis versus 16.24 ms on PostgreSQL.

Reuse the Arrow module's existing projected witnesses to check all qualifying order keys together. Group the retained outer rows without fetching the matching inner HASHes.

[Specification](spec.md) · [Verification plan](plan.md)

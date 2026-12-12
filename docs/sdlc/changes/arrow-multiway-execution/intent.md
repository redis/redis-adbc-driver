# Arrow OLAP join execution

Requested by Albert Wong on 2026-12-12. The work starts from driver
`5cd9ae9f` and module `2eb4b30`.

Reduce SQL latency on TPC-H, TPC-DS, and SSB by keeping larger joins,
grouping, and filtering on typed projected data. The previous SF 0.1
results identify TPC-H Q3, Q13, and Q18 as high-cost queries and SSB Q2.2
as the slowest SSB query. Preserve snapshot and SQL result semantics.

See the [specification](spec.md) and [implementation and verification](plan.md).

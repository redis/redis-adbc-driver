# Intent

Requested 2026-12-02 (UTC) by the user, in the TPC-H SF1 Flex rerun: "move on
to the next slowest TPC-H query", after Q9
([#782](https://github.com/redis/redis-adbc-driver/pull/782)). Base: main
`eb8db398`. Issue: [#636](https://github.com/redis/redis-adbc-driver/issues/636)
(Q21 among the Flex queries that read most of lineitem). See [spec](spec.md),
[plan](plan.md), [validation](validation.md).

Problem:
- **Q21 is the slowest TPC-H query on Flex.** Its best warm run took 98.1 s
  ([Q21 build records](../tpch-q21-semijoin-build/validation.md)). The next
  were Q4 (41.8–60.4 s) and Q3 (38.7–69.7 s).
- **It reads lineitem twice.** Q21's two correlated subqueries are semi-joins
  over lineitem:

  ```sql
  EXISTS (SELECT * FROM lineitem l2
          WHERE l2.l_orderkey = l1.l_orderkey AND l2.l_suppkey <> l1.l_suppkey)
  NOT EXISTS (SELECT * FROM lineitem l3
              WHERE l3.l_orderkey = l1.l_orderkey AND l3.l_suppkey <> l1.l_suppkey
                AND l3.l_receiptdate > l3.l_commitdate)
  ```

  On Flex each is built whole, from its own read of its decorrelated body
  ([Flex whole build](../flex-semijoin-whole-build/intent.md)). Without the
  correlation conditions, both bodies read every lineitem row. Q21 processed
  12,979,395 rows: 2 × 6,001,215 for the builds plus 976,965 for the outer
  join.
- **The server is the limit.** During such a read the Flex shard's main thread
  is at 99.7% CPU, at roughly 5 µs per row; its Search and storage threads
  stay at 5–9%. Reading the table in parallel would gain little, so reading
  fewer rows is the lever.

Outcome wanted:
- Sibling semi-joins of one WHERE clause, whose bodies read the same table and
  would each be built whole before the outer rows anyway, are built from one
  scan of that table.
- Results, NULL semantics, errors and fallbacks stay exactly as before; a body
  that fails falls back on its own.

Scope:
- `go/semijoin.go`, a new `go/semijoin_shared.go` and the WHERE binding in
  `go/exec.go`, with tests and documentation.
- No change to which subqueries become semi-joins, to the eager or adaptive
  choice, to page probes, storage, indexes or publication.
- Not claimed: a general Q21 time. On this memory-pressed host it fell from
  about 100 s to 56 s ([validation](validation.md)); one lineitem read and the
  outer join remain.

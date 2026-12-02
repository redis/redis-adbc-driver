# Intent

Requested 2026-12-02 (UTC) by the user, in the TPC-H SF1 Flex rerun: "move on
to the next slowest TPC-H query", after Q20
([#779](https://github.com/redis/redis-adbc-driver/pull/779)). Base: main
`801e8858`. Issues: [#636](https://github.com/redis/redis-adbc-driver/issues/636)
(Q21 among the Flex queries that read most of lineitem) and
[#648](https://github.com/redis/redis-adbc-driver/issues/648) (the Q1–Q22 Flex
run). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **Q21 doesn't finish on Flex.** With main build `main208`, SF1 Q21 was still
  in `select_scan` after 203 s, with a 5.34 GB Go heap. Then its 8 GB client
  container was killed, so it never returned.
- **Where the memory goes.** Q21's two correlated subqueries are semi-joins with
  a residual comparison ([Q21 residual records](../tpch-q21-semijoin-residuals/intent.md)):

  ```sql
  EXISTS (SELECT * FROM lineitem l2
          WHERE l2.l_orderkey = l1.l_orderkey AND l2.l_suppkey <> l1.l_suppkey)
  NOT EXISTS (SELECT * FROM lineitem l3
              WHERE l3.l_orderkey = l1.l_orderkey AND l3.l_suppkey <> l1.l_suppkey
                AND l3.l_receiptdate > l3.l_commitdate)
  ```

  On Flex, each is built whole: one read of its decorrelated body
  ([Flex whole build](../flex-semijoin-whole-build/intent.md)). That build had
  two costs:
  - `runSelect` decoded all 6,001,215 lineitem rows into maps before returning
    any. Each row's map is about 1.4 KB.
  - The groups then kept every row, because a residual needs inner values.
- **Measured pieces** (main-equivalent build, 2026-12-02):
  - The l2 build alone read the 6M rows in 56 s. It reached an 8.03 GB heap and
    was killed before returning.
  - Q21's outer join, without the subqueries, took 29.9 s and validated.

Outcome wanted:
- The whole build streams its body a page at a time, so only the groups stay
  in memory.
- Each residual group keeps only the inner values that can change an outer
  row's answer, not every row.
- Results, NULL semantics, errors and fallbacks stay exactly as before.

Scope:
- `go/semijoin.go` (the build and group recording) and `go/query.go` (a
  streaming visitor of a plain select), with tests and documentation.
- No change to planning, eligibility, page probes' bounds, storage, indexes or
  publication.
- Not claimed: Q21 under 60 s. Each build still reads lineitem serially on one
  Flex shard (about 56 s), and Q21 has two of them. Sharing one scan between the
  builds, or reading it in parallel, is left as follow-up work.

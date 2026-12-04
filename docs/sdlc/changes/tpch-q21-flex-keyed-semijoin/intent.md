# Intent

Requested 2026-12-04 (UTC) by the coordinating session of the TPC-H SF1 Flex
dev fleet: make TPC-H SF1 Q21 finish under the 60 s statement deadline on
Redis Software Flex. Base: main `17573a06`. Issue:
[#636](https://github.com/redis/redis-adbc-driver/issues/636) (Q21 among the
Flex queries that read most of lineitem). See [spec](spec.md),
[plan](plan.md), [validation](validation.md).

Problem:
- **Q21 still reads all of lineitem.** Its EXISTS and NOT EXISTS over lineitem
  are decorrelated semi-joins. With Flex they are built whole before their
  outer rows are read ([Flex whole build](../flex-semijoin-whole-build/intent.md)),
  and since [#783](../tpch-q21-shared-semi-scan/intent.md) both are built from
  one scan of the table: 6,001,215 rows.
- **That one read is far longer than the deadline.** On the EC2 Flex fleet,
  main's Q21 took 299.5 s with a 900 s deadline: about 15 s for the outer
  join, then 283 s for the shared build's serial read of lineitem, about
  21,000 rows/s ([validation](validation.md)). In the
  [EC2 SF1 run](../../../../benchmarks/olap-release/results/sf1-flex-ec2-681dcd68/README.md)
  it timed out under the 60 s deadline.
- **Few of those rows matter.** The bodies are correlated on
  `l_orderkey = l1.l_orderkey`. Q21's outer side is a join of 75,871 rows
  (late SAUDI ARABIA lines of status-F orders) with 72,110 distinct order keys,
  whose lineitem rows are 356,794 (DuckDB counts on the same data).

Outcome wanted:
- When a join's rows are filtered by decorrelated semi-joins that Flex alone
  would build whole, and their outer keys are few enough, the build reads only
  the inner rows of those keys, once for every sibling body.
- Results, SQL NULL semantics for EXISTS / NOT EXISTS / IN / NOT IN, residual
  predicates, snapshot visibility, errors and fallbacks stay exactly as before.

Scope:
- A new keyed build in `go/semijoin_flex_keyed.go`, its hook in `scanMem`
  (`go/query.go`), a builder merge in `go/semijoin.go`, with tests and
  documentation.
- No change to RAM behavior, to which subqueries become semi-joins, to page
  probes, storage, indexes or publication.
- Not claimed: a general Flex read speedup, or Q21 within the deadline under
  any data distribution; the keyed build applies only when its modelled cost
  is below the whole build's.

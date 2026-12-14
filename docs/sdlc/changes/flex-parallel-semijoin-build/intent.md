# Intent

Requested 2026-12-04 (UTC) by a development session coordinating EC2 work on [#636](https://github.com/redis/redis-adbc-driver/issues/636). The request was to make TPC-H SF1 Q18 finish under the 60 s statement deadline on Redis Software Flex again and to recheck Q4. The user then asked to "fix any issues". Base: main `17573a06`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

On Flex, a semi-join's large inner side is built whole, once (see [flex-semijoin-whole-build](../flex-semijoin-whole-build/intent.md)). The build reads its body through `visitSelectRows`, a single cursor over the table's exact row-ID directories, with no workers (grant 0).

TPC-H Q4's `EXISTS (SELECT * FROM lineitem WHERE l_orderkey = o_orderkey AND l_commitdate < l_receiptdate)` therefore read lineitem's 6.0M rows over one connection. On the issue's EC2 profile, main took 79.7 s with a long deadline, and the shard stayed partly idle. Every other large Flex read in the plan already uses parallel exact-directory readers.

Outcome wanted:
- On Flex, a whole build of a plain filtered table reads disjoint row-ID ranges on parallel workers.
- The builder visits exactly the rows of the serial read, in the same order: newest versions, tombstones and the complete predicate.
- Q4 meets the 60 s deadline on the issue's profile and still validates against DuckDB.
- When no free capacity exists, the build keeps the serial read. It must never wait for workers that its own statement holds.

Excluded:
- **Q18.** Its time is the shard main thread's per-row read cost, which depends on whether lineitem is in the RAM tier. With lineitem warm, main already validates under the deadline (see [validation](validation.md#q18-finding)).
- RAM behavior, other readers, result semantics, and errors.

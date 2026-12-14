# Intent

2026-12-08; base `6ae1cd0a` (main). Requested through the remaining work on
[#679](https://github.com/redis/redis-adbc-driver/issues/679), which stayed open after
[#902](https://github.com/redis/redis-adbc-driver/pull/902)
([join-row-columns-679](../join-row-columns-679/intent.md)). Status: proposed in a pull
request; not merged or released. See [spec](spec.md), [plan](plan.md),
[validation](validation.md).

## Problem

#902 kept the streamed join's retained dimension rows in typed columns. Its record left the
fact rows and the join's output rows as maps ([plan](../join-row-columns-679/plan.md#remaining)).
In the subset TPC-H Q9 profile on main `6ae1cd0a` (SF 0.1, Redis Software Flex), these were the
largest join-side allocations:

- copying dimension columns into every output map (`colStore.copyRow`): about 8% of the bytes;
- decoding rows into new maps (`hashReplyLayout.decodeInto` and `scanIter.rowMap`), most of
  them the owned fact maps: about 12%.

Q9's `profit` derived table is a plain select list over a six-table join. The join built one
map per joined row, and `scanMem` held every one of them. The derived table then evaluated
its select list over the held rows and kept only the computed values. Each map entry is a
separate heap object, because a 144-byte `Value` is larger than a Go map stores inline. So
every joined row allocated its entries, and the collector marked them until the whole join
was done.

## Desired behavior

- When the only consumer of a streamed join is a select list that reads nothing but the current
  row, evaluate each joined row as the join produces it, without building or holding an output
  map per row.
- The parallel fact workers decode their facts into reused row maps and hand the coordinator
  each fact's values once, instead of each output row's full map.
- Keep results, row order, NULLs, value types, errors and their precedence, Arrow ownership,
  cursor cleanup and cancellation identical.

## Consumers

`selectScanned`'s select-list evaluation over a streamed star or snowflake join
(`snowflakeJoinRows`): a derived table such as Q9's `profit`, and a top-level select list
with no aggregate, window, ORDER BY or LIMIT.

## Exclusions

- Aggregates over the join at the same level (the Q3 and Q5 shapes) and every other consumer
  keep the map pages.
- The derived table's result rows: `memTable` still builds a map per result row for the outer
  query.
- A smaller `Value`, for the layout reasons in
  [#889's spec](../join-row-representation-679/spec.md).
- go-redis reply parsing and HMGET command construction.
- An SF1 latency gain. Workers mostly wait on replies at that scale, so allocation and GC share
  are reported separately from latency.

## Unresolved

No review or acceptance decision has been recorded.

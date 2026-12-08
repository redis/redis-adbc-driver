# Intent

2026-12-08; base `b3157cec` (main). Requested through the remaining work on
[#679](https://github.com/redis/redis-adbc-driver/issues/679), which stayed open after
[#889](https://github.com/redis/redis-adbc-driver/pull/889)
([join-row-representation-679](../join-row-representation-679/intent.md)). Status: proposed
in a pull request; not merged or released. See [spec](spec.md), [plan](plan.md),
[validation](validation.md).

## Problem

#889 made each decoded row cheaper, but it did not lower the GC share of the subset TPC-H Q9
profile on Redis Software Flex: about 25% of CPU samples on both builds. Its record concluded
that a further reduction needs one of the representations the issue lists: column-typed
batches, positional `[]Value` rows sharing one column index, or `ColType` held by reference.

The baseline profile for this change (main `b3157cec`, TPC-H SF 0.1 on Flex) located the
remaining bytes:

- About 44% of Q9's allocation comes from the parallel dimension reads, mostly decoding the
  orders and partsupp rows into maps that the streamed join then retains.
- About 23% comes from the parallel fact workers.
- About 5% comes from the dimensions' string bucket keys and bucket slices.
- About 22% is go-redis reply parsing and HMGET command construction, which no row
  representation changes.

Each retained dimension row stayed a `map[string]Value`. A `Value` is 144 bytes, more than a
Go map stores inline, so every entry is a separate heap object that the collector marks on
every cycle while the join runs. Every fact row also built one `starRowKey` string per
dimension to look up its bucket.

## Desired behavior

- Retain streamed join dimension rows column by column, with pointer-free storage for integer,
  date and time columns.
- Find integer join keys without building key strings on either side.
- Stop allocating a row map per row on dimension scans that copy their rows.
- Keep results, NULLs, value types, errors, Arrow ownership, cursor cleanup and cancellation
  identical.

## Consumers

The streamed star and snowflake joins (`streamJoinPages`), which serve the dimension
preparation, the serial and parallel fact probes, sideways filters, cross-key reductions, fact
key demand and the partitioned spill.

## Exclusions

- The join's output rows and the fact rows: they stay maps, because the materialized
  derived-table consumers (`scanMem`, `evalItems`, `memTable`) and the aggregates take maps.
- A smaller `Value` (`ColType` by reference), for the layout reasons in
  [#889's spec](../join-row-representation-679/spec.md).
- go-redis reply parsing and command construction.
- An SF1 latency gain. Workers mostly wait on replies at that scale, so allocation and GC share
  are reported separately from latency.

## Unresolved

No review or acceptance decision has been recorded.

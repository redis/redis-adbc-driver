# Intent

2026-12-08; base `786ad064` (main). Requested through the remaining work on
[#679](https://github.com/redis/redis-adbc-driver/issues/679), which stayed open after
[#889](https://github.com/redis/redis-adbc-driver/pull/889),
[#902](https://github.com/redis/redis-adbc-driver/pull/902) and
[#908](https://github.com/redis/redis-adbc-driver/pull/908)
([join-transient-rows-679](../join-transient-rows-679/intent.md)). Status: proposed in a pull
request; not merged or released. See [spec](spec.md), [plan](plan.md),
[validation](validation.md).

## Problem

#908 let a derived table's select list read a streamed join's rows as transient rows. Its
record left two row-map consumers ([plan](../join-transient-rows-679/plan.md#remaining)):

- **The derived table's result rows.** `memTable` built one `map[string]Value` per result row
  as soon as the derived table was evaluated. In the subset TPC-H Q9 profile on Redis Software
  Flex, that was about 4% of the bytes (109 MB over five runs). Q9's outer query reads those
  rows once, to aggregate them, and keeps nothing of each row but its group's accumulators.
  A `Value` is 144 bytes, larger than a Go map stores inline, so each entry of each map was an
  allocation of its own.
- **Aggregates over a streamed join at the same level** (the TPC-H Q3 and Q5 shapes). The
  join built a new map for every output row and handed the aggregate pages of them
  (`scanStarJoinPages`), although the aggregate reads each row once and keeps nothing of it.

## Desired behavior

- The driver's serial aggregate (`serialDriverAggregate`) reads both inputs as transient
  rows: one scratch map, rewritten for every row, instead of a new map per row.
- A derived table's or WITH query's rows stay as the query returned them, one `Value` per
  column, until a reader needs maps. Readers that need maps get the same maps as before.
- Keep results, row order, NULLs, value types, errors and their precedence, Arrow ownership,
  cursor cleanup and cancellation identical.

## Consumers

- `serialDriverAggregate` over a streamed star or snowflake join (Q3, Q5).
- `serialDriverAggregate` over an in-memory relation held by position: the outer aggregates
  of Q7, Q8 and Q9 over their derived tables, and the same shapes over WITH queries.

## Exclusions

- A relation renamed by a column alias list (`AS x(a, b)`, as in TPC-H Q13) is read as a
  one-item join and still copies its rows into maps.
- Select lists, set operations, window functions and every other consumer of a held
  relation build its maps once, as `memTable` did.
- Aggregates that run elsewhere: native Search reducers, the typed partial aggregates and
  the parallel union aggregates keep their own inputs.
- go-redis reply parsing, HMGET command construction and `snapshotKeyPair`, which #908's
  record found are now about two fifths of Q9's bytes. They are not row representation work.
- An SF1 latency gain. Workers mostly wait on replies at that scale, so allocation and GC
  share are reported separately from latency.

## Unresolved

No review or acceptance decision has been recorded.

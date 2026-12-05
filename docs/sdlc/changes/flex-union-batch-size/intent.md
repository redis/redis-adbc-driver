# Intent

Requested 2026-12-04 (UTC) in a development session: parallel EC2 work on the open TPC-H SF1 issues on Redis Software Flex, with this workstream on [#636](https://github.com/redis/redis-adbc-driver/issues/636)'s Q5, then "fix any issues". Base: main `17573a06` (driver code as at `42ef6b47`). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

TPC-H SF1 Q5 timed out in the last EC2 pass, on main `681dcd68`. Its parallel star reader read all 6.0M `lineitem` rows in exact-directory ranges, about one Redis command per row. Since [flex-split-candidates](../flex-split-candidates/intent.md) (#801, after that pass), Q5's ASIA supplier demand is read instead as Search candidates, 1,201,113 rows, in batches under Search's result limit. On this workstream's EC2 host, main validated Q5 at a 31.3 s median.

About 16 s of that is the candidate read, and most of it is one batch. The demand is 1,608 `l_suppkey` ranges, split into 7 batches of up to 256 ranges and read 6 at a time. Search's cost per matched row is not even across the key range: 18 µs at the lowest supplier keys, 122 µs at the highest. So one batch took 15.3 s on its own, while the 7 batches added up to about 55 s of Search work, a 9 s share for each of 6 workers.

This host's `lineitem` index had the operator-approved 20,000-row rewrite ([#809](https://github.com/redis/redis-adbc-driver/issues/809)). On a second, clean load (the Q9 workstream's host), the same read cost a third of the Search work and took 3.4-3.6 s, still with one batch last. A first version, batches of at most 32 ranges, made Q2 2.0 s slower: its `partsupp` read repeats a 743-range part union in every batch.

Outcome wanted:
- A split key union's read spreads its Search work over the workers even where its cost per term is skewed, with the same candidates, proofs, fallbacks and result-limit handling.
- Unions that are not split today stay one query.
- Q5's candidate read, and Q5, get faster on the same host, with no query slower.
- Batch sizes hold up on a clean load too, and don't multiply the cost of the rest of a query that every batch repeats.
- Main's later TAG key mirror unions ([#834](https://github.com/redis/redis-adbc-driver/pull/834)) and the keyed semi-join's batches ([#818](https://github.com/redis/redis-adbc-driver/pull/818)) read as on main ([spec](spec.md#tag-key-mirror-unions)).

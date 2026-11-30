# Intent

Requested 2026-11-29 (UTC) in a development session ("Yes, tune budget", in answer to whether to raise the shared Flex candidate budget next). This change is a step towards [#713](https://github.com/redis/redis-adbc-driver/issues/713) (TPC-DS SF1 Q78) on Software Flex. Base: main `60a66a0e`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

With Flex, a parallel reader reads a filter's complete Search candidates instead of the table's whole row-ID directory when they fit the shared candidate budget, `flexSharedCandidates`. The readers are a streamed join's fact or dimension, or, since [#739](https://github.com/redis/redis-adbc-driver/pull/739), a partitioned aggregate. The budget is 524,288 rows and 64 MiB of key bytes, for every table.

After [#740](https://github.com/redis/redis-adbc-driver/pull/740), Q78's `ss` WITH query reads `store_sales` for the year 2000 only: about 576,000 of its 2,880,404 rows at SF1. That is just over the budget, so it still read the whole directory, 90 s of the query's 141 s on the SF1 Flex fixture. The same holds for any filter keeping between 524,288 rows and most of a large table: a year of `store_sales`, or two of `catalog_sales`.

The budget bounds one transient materialization: the reply, the ID set and its sort. Search itself returns at most `search-max-search-results` (1,000,000 by default) per query. A table of millions of rows can afford a larger set when it is a small part of the table.

Outcome wanted:
- Scale the shared budget with the table, up to half of its rows and Search's default result limit, with key bytes in proportion.
- Leave smaller tables, and the other budgets, as they are.

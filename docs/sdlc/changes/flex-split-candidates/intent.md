# Intent

Requested 2026-12-04 (UTC) in a development session ("can you work on https://github.com/redis/redis-adbc-driver/issues/801 with an aws ec2 instance"). Issue: [#801](https://github.com/redis/redis-adbc-driver/issues/801), SSB SF1 Q3.1 on Software Flex. Base: main `83405912`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

With Flex, a parallel star reader reads its fact filter's complete Search candidates instead of the fact's whole row-ID directory when they fit the shared budget, `flexSharedFor`. Since [flex-shared-budget](../flex-shared-budget/intent.md), that budget is up to half of a large table, but at most 1,000,000 rows: Search's default `search-max-search-results`, the most keys one FT.SEARCH returns.

SSB Q3.1's fact filter is `lineorder`'s key demand: 72 date ranges (1992–1997) and 350 ASIA supplier ranges. They keep about 1.23M of the 6.0M rows at SF1, over 1,000,000. So the reader read all of `lineorder` in exact directory ranges, about one Redis command per row. On the issue's EC2 profile, that took the query past its 60 s deadline at 5.78M rows.

The demand is a union of disjoint ranges on one fact column. Its batches (see [flex-search-union-cost](../flex-search-union-cost/intent.md)) already read a large union exactly, each under its own index proofs. Batches smaller than the result limit can return a set larger than it.

Outcome wanted:
- When a parallel reader's query on a large table has a splittable key union, read its complete set as batches that each fit the limit, up to half of the table (at most 2,000,000 rows).
- Keep every other reader, budget and table as they are. A batch that still exceeds the limit falls back to the directory, as now.
- Q3.1 meets #801's success criterion on its profile: a warm-up and three timed runs under 60 s, validated against DuckDB.

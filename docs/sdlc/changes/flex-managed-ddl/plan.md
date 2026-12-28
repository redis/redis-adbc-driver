# Managed DDL on Redis Software Flex — plan

2026-12-28 · Baseline `81b86fb7` · Implemented

1. Audit the SQL entry points and reproduce the native refusals.
2. Route managed Flex ALTER through snapshot DDL. Reuse its rebuild for
   CREATE INDEX and stage the name alongside the replacement descriptor.
3. Restore the existing assertions on Flex. Run native validation and focused
   Go coverage on verified 4× QPF Flex and RAM, including pinned readers and
   failed publication.
4. Update the active Flex and SQL docs and record the [observed results](validation.md).

See the [intent](intent.md), [specification](spec.md),
[ALTER TABLE #325](https://github.com/redis/redis-adbc-driver/issues/325) and
[CREATE INDEX #326](https://github.com/redis/redis-adbc-driver/issues/326).

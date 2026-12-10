# Spec

2026-12-09; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Contract

A live HASH table in Flex mode has the [default mode's live contract](../../../live-hash-tables.md), with these differences ([Redis Flex](../../../redis-flex.md#live-hash-tables)):

- **Plain index.** A registration made in Flex mode records `plain_index` on the table and its columns, like Flex mode's managed tables. Its FT.CREATE keeps LANGUAGE_FIELD and SCORE_FIELD and omits PAYLOAD_FIELD. Its attributes have no SORTABLE or UNF, and its TAGs have no INDEXEMPTY. Neither mode adds TAG key mirrors to a live index. Default-mode definitions are unchanged.
- **Where the mode is set.** Registration, SQL CREATE TABLE and CREATE TABLE AS, Arrow creation, evolution candidates and live Arrow replacement all set the index mode from the connection (`setLiveIndexMode`). Validation, resume and recovery rebuild the recorded definition.
- **Default-mode refusal.** A default-mode connection refuses a plain live table, from SQL, evolution or Arrow replacement. The error is the one it gives a managed table created in Flex mode: `… was created in Flex mode: plain-index tables require adbc.redis.flex=true`.
- **Live statements keep the connection's mode.** The isolated live execution store copies the Flex flag. Its planning pushes down only what a plain index answers: no TAG prefix queries, and no INDEXEMPTY lookups. The full SQL predicate is always the residual.
- **INKEYS misses.** In Flex mode a live read measures each SCAN key that its INKEYS batch didn't match. It uses the read-only Redis Function that unmanaged Flex reads use (`flexInkeysSizes`). A key that may be a HASH over 8 MiB stays a candidate, so it is fetched and checked against the predicate; other misses are excluded. Unmanaged reads still fail on such a key (`flexInkeysMisses`). An error or partial reply fails the read; nothing is resent.
- **Writes.** Live SQL INSERT, UPDATE, MERGE and Arrow append have no 8 MiB bound in either mode: the unmanaged 8 MiB INSERT refusal skips live rows. In Flex mode, a live SQL INSERT checks every row against the 24 MiB per-row Redis Function ceiling (`rowCallBytes`) before writing any. Live Arrow append keeps the shared source writer's per-row check. Both return InvalidArgument `live INSERT row exceeds 24 MiB`.
- **Unchanged refusals.** A bound shared read view refuses live tables, as in default mode. Flex mode still refuses materialized views, including those over live tables. `pg_stat_user_tables.n_live_tup` for a live table counts the HASHes directly under its prefix, without FT.AGGREGATE.

## Tests

- New `TestLiveFlexMode` (Go, `REDIS_URI`) runs in both modes. It registers HASHes, including one with an empty field, a key with a NUL byte (asserted to contain the zero byte) and a nested HASH that is never a row. It checks:
  - the recorded `plain_index`, and the FT.INFO attributes in each mode;
  - range, equality, IN, empty-string, LIKE-prefix, `__key`, IS NULL and count reads;
  - INSERT, UPDATE and DELETE, verified in Redis.
  - It writes a 9 MiB HASH directly and logs whether INKEYS misses it. Filtered reads must still return it.
  - It inserts a 9 MiB row with SQL INSERT and another with Arrow append, reads each back, and deletes the first with SQL.
  - On Flex it expects `live INSERT row exceeds 24 MiB` for a two-row INSERT whose second row is 25 MiB, with neither key written.
  - It runs SQL CREATE TABLE, TRUNCATE and DROP in `redis_live`.
  - On Flex, a default-mode connection must refuse the table.
- The existing live tests no longer skip in Flex mode: the live-registration and live-option helpers fail the test on any error. Tests that compared DUMP bytes of source HASHes use `sourceImage`, which is DUMP on RAM. On Flex it is sorted HGETALL plus per-field HPEXPIRETIME, because creating or dropping a disk index over a key changes its DUMP bytes ([validation](validation.md#findings)).
- `TestLiveHashPartitionIndexDefinitionChanged` changes the index on Flex with FT.DROPINDEX and FT.CREATE, since Search on Flex has no FT.ALTER.
- `TestLiveRebuildSequence` checks Flex mode's materialized-view refusal and skips the refresh on Flex.
- `TestFlexAutoDetectOnFlex` registers a live table in auto-detected Flex mode.
- The refusal unit test expects `foreign_indexes`, no longer live tables, to be refused at Open.
- `TestPackageAPICallerStopAtEveryCommand` no longer probes the live refusal.
- The Flex snapshot harness's command guard admits FT.CREATE without SKIPINITIALSCAN for live indexes (`adbc_live1_{meta}_…`) only: registration needs the initial scan of existing HASHes. It still refuses SORTABLE, UNF, SORTBY, DD and FT.AGGREGATE.

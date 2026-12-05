# Spec

2026-12-05; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Contract

`flexUnsupported(operation)` returns `adbc.Error{Code: NotImplemented, SqlState: "0A000", Msg: "[redis] Flex mode does not support <operation>"}`, built with `stateErrorf(stateFeatureNotSupported, …)`. Its 22 call sites keep their operations:
- ALTER TABLE, CREATE INDEX, materialized views and their refresh;
- live HASH tables (the `live tables` database option included) and foreign indexes (`foreign_indexes`, managed foreign indexes);
- adopted and application index reads, unbounded server pipelines, HASH field retrieval on a deployment without it, deletion of application data;
- row IDs beyond 2^53.

The statement and connection exits (`invalidArg`, `wrapErr`, `wrapRedis`) already keep an `adbc.Error`'s SQLSTATE, so the C boundary and Python see `0A000`. In Python, `adbc_driver_manager` maps `NotImplemented` to `NotSupportedError` and appends `SQLSTATE: 0A000` to the message.

## Checks

- `TestFlexRefusalSQLState` (unit, no Redis): the error's status, SQLSTATE and message; the SQLSTATE through `invalidArg`, `wrapErr` with and without a prefix, `wrapRedis` and `errors.Join`; and a real `Open` with `adbc.redis.flex=true` and `adbc.redis.live_tables=true`, which Flex mode refuses before it dials. It fails on `main`, where the SQLSTATE is empty.
- `isFlexRefusal` (`flex_harness_test.go`) requires NotImplemented, `0A000` and the operation's message. `skipFlexRefusal`, `checkFlexRefusal` and the helpers built on them (`execOrSkipFlex`, `skipFlexStatement`, `registerLiveOrSkipFlex`) use it, so every refusal assertion of the `REDIS_URI` suite on a Flex database checks the SQLSTATE. `TestFlexMode` (`REDIS_FLEX_URI`) checks its ALTER refusal the same way.
- In default mode the helpers' behavior is unchanged: they fail on any error.

## Risks

A client that matched an empty SQLSTATE for these errors now sees `0A000`. The status and message are unchanged.

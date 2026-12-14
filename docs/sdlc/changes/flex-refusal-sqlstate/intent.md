# Intent

2026-12-05. Requested by the user in a Claude Code session: "work on github issues 839, 840, 841, 842 until close". This record covers [#839](https://github.com/redis/redis-adbc-driver/issues/839), based on `main` `7706e8fc`. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

In Flex mode each refused operation returns ADBC `NotImplemented` with no SQLSTATE, for example `ALTER TABLE t ADD COLUMN z INTEGER`: `Not Implemented: [redis] Flex mode does not support ALTER TABLE`, with an empty `adbc.Error.SqlState`. `flexUnsupported` (`go/flex.go`) builds the error with `errorf`. The driver's other unsupported-feature errors use `stateErrorf(stateFeatureNotSupported, …)`: SQLSTATE `0A000` (feature_not_supported) with the same status, as PostgreSQL does. #838's run of the ordinary `REDIS_URI` suite on a Flex database found it.

## Desired outcome

- Every Flex refusal built by `flexUnsupported` carries `0A000` with `NotImplemented`, so a client that branches on SQLSTATE handles it like any other unsupported feature.
- The Flex refusal test helpers require that SQLSTATE, so the suite's refusal assertions check it on a Flex database.
- [Flex scope](../../../redis-flex.md) says so.

## Exclusions

- The status, the message text and where each refusal happens stay as they are.
- Other NotImplemented errors that are not "Flex mode does not support …" refusals keep their current form: a default-mode connection's refusal of a table created in Flex mode, Flex capability-probe failures, and the unmanaged-HASH size limits of `flex_inkeys.go`.

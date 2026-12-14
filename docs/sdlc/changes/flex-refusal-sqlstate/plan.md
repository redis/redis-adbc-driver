# Plan

2026-12-05; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

- `go/flex.go`: `flexUnsupported` uses `stateErrorf(stateFeatureNotSupported, …)`.
- `go/flex_refusal_test.go`: `TestFlexRefusalSQLState`.
- `go/flex_harness_test.go`: `isFlexRefusal`, used by `skipFlexRefusal` and `checkFlexRefusal`.
- `go/flex_mode_test.go`: `TestFlexMode`'s ALTER refusal uses `isFlexRefusal`.
- `docs/redis-flex.md`: the refusals' status and SQLSTATE.

## Order

1. Capture the failing unit test on `main`, then fix `flexUnsupported`.
2. Run `gofmt`, `go vet ./...` and the unit-only pass.
3. On a dedicated EC2 host, start a single-node Software Flex fixture with `flex-setup.sh` (Flex v2, Search on disk, verified 4x QPF). Run the root package's `REDIS_URI` suite on it, then the `REDIS_FLEX_URI` Flex tests. Every refusal skip must pass the stricter helper; compare the failures with #838's known Flex failures.
4. Terminate the host and record the run in [validation](validation.md).

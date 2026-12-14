# Plan

2026-12-05; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

- `go/tags.go`: `prefixComplete` returns early in Flex mode; the prefix-expansion comment says so.
- `go/flex_tag_prefix_test.go`: `TestFlexTagPrefixNotProfiled`.
- `go/tag_exactness_integration_test.go`: `TestSQLTagPrefixExpansion` counts profiles.
- `docs/redis-flex.md`: TAG prefix, suffix and infix queries aren't pushed down on Flex.

## Order

1. Capture the failing unit test without the fix, then fix `prefixComplete`.
2. Run `gofmt`, `go vet ./...` and the unit-only pass.
3. On a dedicated EC2 host, start a single-node Software Flex fixture with `flex-setup.sh` (Flex v2, Search on disk, verified 4x QPF). Run the TAG tests, then the whole root package's `REDIS_URI` suite.
4. On the same host, start a dedicated Software RAM fixture with `software-setup.sh` (verified 4x QPF) and run the TAG tests in default mode.
5. Terminate the host and record the runs in [validation](validation.md).

# Plan

2026-12-03; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/flex_inkeys.go`: the limit, the bound, the read-only size function and
  `flexInkeysMisses`.
- `go/flex_unmanaged.go`, `go/partition_retained_capture.go`: measure the keys
  INKEYS doesn't match, in Flex mode.
- `go/unmanaged_insert.go`: the Flex INSERT refusal.
- `go/keyrows.go`, `go/unmanaged.go`: `keyRowUpdateLua` split into its checks
  and writes (same bytes), and the Flex UPDATE check and function.
- `go/unmanaged.go`: the adoption checklist names the added read permissions.
- `go/redis_functions_manifest.go`: regenerated (`go generate .`).
- `go/flex_inkeys_test.go`: unit tests with a fake pipeline client.
- `go/flex_unmanaged_large_hash_integration_test.go`: the #796 reproduction on
  Flex and RAM, and the size function against the server.
- `docs/redis-flex.md`, `docs/unmanaged-tables.md`.

## Order

1. Reproduce with the issue's fixture through the driver, and with `redis-cli`
   find what the miss depends on: the serialized size, the crossing write, and
   the duplicate documents.
2. Capture the failing case: the integration test fails on the unfixed branch.
3. Add the bound, the size function and the read and INSERT checks; show the
   unit tests fail with the call sites disabled.
4. Unit-only pass, static checks, focused unmanaged tests on Flex and RAM, and
   the Flex full suite.
5. Follow-up in the same PR: capture an UPDATE that grows a HASH to 8 MiB on
   Flex, add the UPDATE check and function, and rerun the unit pass, static
   checks and focused unmanaged tests on Flex and RAM.

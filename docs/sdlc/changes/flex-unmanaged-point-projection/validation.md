# Validation

2026-12-28 · Redis Software RAM and Flex v2 with Search on disk, Redis 8.8.0,
three shards each. The fixture setup gates verified active 4× QPF, six Search
workers, `mnp` routing and 32 connections before testing.

- On `368a0b950`, the updated Flex regression expected HMGET and observed
  HGETALL for both SELECT and DML with streaming enabled and disabled.
- With the patch, point-read and projection tests pass on RAM and Flex. They
  cover exact large integers, binary keys, all-NULL fallback, missing and
  wrong-type keys, projected `UPDATE` and `DELETE` with `RETURNING`, and
  preservation of unrelated HASH fields. Flex source-write, index-membership
  and read-error tests also pass.
- The unit suite with Redis endpoints unset, `go vet ./...` and
  `git diff --check` pass.
- Two failures from the broader Flex selection reproduced with the baseline
  driver on the same fixture. `TestFlexUnmanagedForeignMembership` still
  expects switching to managed discovery to be refused, although managed
  discovery now succeeds. `TestFlexUnmanagedLargeHashes` observed an INKEYS
  miss for a HASH below the driver's 8 MiB ambiguity threshold, so the test
  did not receive the refusal it expected. Neither case depends on projected
  fetching.

See the [intent](intent.md), [specification](spec.md) and [plan](plan.md).

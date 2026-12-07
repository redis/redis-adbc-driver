# Plan

2026-12-07; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Make the ALTER step Flex-aware in the Go and Python shared-snapshot tests, and add the lease-renewal test.
2. Run the shared-snapshot Go tests on Redis Software RAM and on a Software Flex fixture with verified 4x QPF in Flex mode. Run the Python release-gate test on Flex, as changed and as on `main`.
3. Document Flex support (all tests pass): a snapshot-modes table in [Redis Flex](../../../redis-flex.md#snapshot-modes) and a note in [shared read snapshots](../../../shared-read-snapshots.md#flex-mode). Had a test failed, the plan was an early `acquire` refusal in Flex mode.

# Intent

2026-12-07. Requested in a Claude Code session: "work on github issues 758+". This record covers [#775](https://github.com/redis/redis-adbc-driver/issues/775), on `main` `4a641e2f`. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

Connection-scoped [shared read snapshots](../../../shared-read-snapshots.md) (#365) had no validation in Flex mode, and the Flex docs didn't say which snapshot modes Flex supports. The Airbyte source's `shared_snapshot` mode depends on the shared view.

The shared-snapshot tests already run against the snapshot fixture. But in Flex mode, `TestSharedSnapshotMetadataAndSequentialReads` skipped at its `ALTER TABLE` (Flex mode refuses ALTER, #839). So the main acquire, sequential-read and metadata test never ran there. Nothing checked that a pin's lease renews while a longer view lives, in either mode.

## Desired outcome

- The shared-snapshot acceptance tests run in Flex mode on Software Flex: acquire, reads of several tables, DML and compaction while pinned, lease renewal, expiry and release.
- Depending on the result, the docs either say the shared view is supported in Flex mode, or `acquire` refuses early there.
- The Flex docs say which snapshot modes Flex mode supports. The issue names `docs/redis-flex-stopgap.md`; that page is now [Redis Flex](../../../redis-flex.md).

## Exclusions

- No driver code change, unless the tests find a defect.
- ALTER TABLE stays refused in Flex mode (#839). The tests check the refusal and carry on.
- Redis Cloud Flex and multi-shard Flex databases are not covered.

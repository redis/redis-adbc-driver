# Spec

2026-12-07; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Contract

The shared view's contract in Flex mode is the [default mode's](../../../shared-read-snapshots.md), on managed tables. Flex mode's own refusals still apply, with or without a bound view:
- ALTER TABLE returns NotImplemented with SQLSTATE `0A000`.
- Flex mode refuses `adbc.redis.live_tables`.

Unmanaged registrations are listed while a view is bound, and SELECT on them is refused, as in default mode. [Redis Flex](../../../redis-flex.md#snapshot-modes) has a table of the snapshot modes.

## Tests

- `TestSharedSnapshotMetadataAndSequentialReads` (Go) checks that Flex mode refuses the ALTER (`checkFlexRefusal`) and runs the rest of the test. It used to skip at that point. In default mode it runs the ALTER as before.
- New `TestSharedSnapshotLeaseRenewal` (Go): a view with 300 s retention (longer than the 2-minute pin lease). The test reads the pin record's `expires` from the snapshot catalog and waits up to `snapshotLease/4 + 30 s` for it to increase. Meanwhile another connection updates the row. The bound connection still reads the old value and reports its generation. Release removes the pin, and the connection then reads the new value. It runs in both modes.
- `python/tests/test_shared_snapshot.py` (the release-gate test) reads the connection's `adbc.redis.flex`. In Flex mode it expects the ALTER's "Flex mode does not support ALTER TABLE" error, then runs TRUNCATE and DROP on a new cursor. In default mode nothing changes.

The other `TestSharedSnapshot*` tests needed no change for Flex mode. `TestSharedSnapshotDiscoveryWithLiveTables` already checks Flex mode's refusal of live tables and then skips.

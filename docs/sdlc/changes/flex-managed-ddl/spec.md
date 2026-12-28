# Managed DDL on Redis Software Flex — specification

2026-12-28 · Baseline `81b86fb7` · Implemented

- Use the normal managed path for add, drop and rename column, type conversion,
  nullability, supported constraint and default changes, identity changes, and
  table rename. Existing semantic checks and SQLSTATEs apply.
- Share immutable segments for definition-only changes. A rewrite uses the
  exact row directory of a pinned input. Preserve visible rows, physical row
  IDs, exact HASH values for unconverted fields, NULLs and source provenance.
- Named CREATE INDEX builds and verifies a new layout when it adds attributes.
  An index name over existing attributes only updates the catalog. Publish
  name and descriptor under the same guarded compare-and-swap. DROP INDEX
  removes the name and keeps the table's physical attributes.
- Use plain Search schemas on Flex. Older readers retain their segments. Failed
  copies, validation failures, index errors and publication conflicts leave the
  original state visible and private output reclaimable.
- Validate on Redis Software RAM and Flex v2 with effective 4× QPF. Retain
  the native assertions and check Search contents, publication and recovery.

See the [intent](intent.md), [plan](plan.md),
[ALTER TABLE #325](https://github.com/redis/redis-adbc-driver/issues/325) and
[CREATE INDEX #326](https://github.com/redis/redis-adbc-driver/issues/326).

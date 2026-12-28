# Flex native validation follow-up — validation

2026-12-28 · Baseline `de0efc63`

Verified on disposable Redis Software RAM and three-shard Flex v2 fixtures
with TLS/RESP3 and active 4× QPF. The Flex fixture used Software 8.2.6-58,
Redis 8.8.0 and Search 8.8.8 with Search on disk. Management checks confirmed
6 Search workers, `mnp` routing, 32 connections and noeviction.

## Targeted native ADBC

The same four cases failed on the pre-change driver and passed unchanged
after the fix.

| Case | Before | After |
|---|---|---|
| `test_generated_keys_uuid_cte_indexes_and_materialized_view` | CREATE MATERIALIZED VIEW returned `0A000` | Passed |
| `test_get_objects_type_filter_composes_with_discovery_filters` | Materialized-view setup returned `0A000` | Passed |
| `test_get_objects_type_filter_matrix` | Materialized-view setup returned `0A000` | Passed |
| `test_balanced_partition_strategy` | A partition returned 0 rows instead of 125 | Passed |

The full native suite passed 584 tests and 3 subtests on each of RAM and Flex,
with zero failures or setup errors.

## Go verification

The selected Flex REDIS_URI suite recorded 18 top-level passes, 2 skips and
one expected failure. It covered materialized-view refresh, pinned readers,
generation reclamation, catalog discovery, and balanced partition coverage
after later writes and DDL. Refresh coverage also checks that the published
TAG and NaN facts match each new generation. A separate Flex snapshot run
passed the count-budget fallback, materialized-view refresh over live sources,
and live-schema rebuild tests. The corresponding focused Go suite and refresh
over live sources passed on RAM.

The only failure in that selection was the existing `TestSQLTagLongValues`
allowlist entry, upstream MOD-22185. Search on Flex rejected a TAG value
whose 4,096-byte cut split a UTF-8 character.

Unit-only `go test -count=1 -p 1 ./...`, `go vet ./...`, Go formatting and
`git diff --check` passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

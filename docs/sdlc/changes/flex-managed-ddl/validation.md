# Managed DDL on Redis Software Flex — validation

2026-12-28 · Baseline `81b86fb7`

The development fixtures used Redis Software and TLS/RESP3. The three-shard
Flex v2 fixture used Search on disk, Redis 8.8.0, Search 8.8.8 and Software
8.2.6-58. Management verification confirmed active 4× QPF, 6 Search workers,
`mnp` routing, 32 connections and noeviction. The three-shard RAM fixture was
provisioned and verified with `make -C go redis-up`.

## Native ADBC

The pre-change library reproduced the two explicit SQL refusals in the
representative ALTER and CREATE INDEX cases. The final focused run selected
the six cases listed in the historical report.

| Case | Flex | RAM |
|---|---|---|
| `test_set_and_drop_not_null` | Passed | Passed |
| `test_alter_type` | Passed | Passed |
| `test_column_null_counts_defaults_and_nan` | Passed | Passed |
| `test_partition_validation_and_empty` | Passed | Passed |
| `test_primary_key` | Passed | Passed |
| `test_generated_keys_uuid_cte_indexes_and_materialized_view` | CREATE INDEX and the filtered result passed. The later CREATE MATERIALIZED VIEW returned `0A000`. | Passed |

The earlier full Flex runs with 256 MiB and 1,024 MiB of RAM hit the per-shard
Search write-buffer ceiling. Those runs cannot establish full-suite coverage.
The focused run used 3,072 MiB of RAM and reached all six cases without a setup
error. Native assertions and selection markers are unchanged. The full native RAM
run passed 584 tests and 3 subtests. The full native Flex run on the 3,072 MiB
fixture passed 580 tests and 3 subtests, with two failures and two setup
errors. The remaining failures were the materialized-view step reported above
and `test_balanced_partition_strategy` (an empty partition where 125 rows were
expected). Both GetObjects setup errors attempted to create a materialized view. The
pre-change library reproduced the balanced-partition failure and both
GetObjects setup errors on the same fixture.

## Go checks

The selected Flex `make -C go test-flex-uri` run passed 144 top-level tests
and skipped 72, with zero failures. A separate Flex snapshot run passed 15 top-level tests, including the
managed ALTER and CREATE INDEX cancellation/deadline sweeps, metadata-only
publications, shared-reader isolation, row rewrite and source-key checks.
The corresponding focused ALTER, named-index, shared-snapshot, terminal index
failure and cancellation/deadline suites passed on RAM. The
named-index test injected a refusal after a real private index had been created
and verified that the published catalog, rows and index name stayed intact.
A separate value-facts regression covers an updated TAG value with trailing
space, a retained NaN, a deleted row and a NULL. It also checks that naming an
existing Search attribute preserves the physical layout.

The unit-only `go test -count=1 -p 1 ./...`, `go vet ./...`, Go formatting,
Markdown link and `git diff --check` checks passed.

See the [intent](intent.md), [specification](spec.md) and [plan](plan.md).

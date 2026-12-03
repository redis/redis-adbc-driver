# Plan

2026-12-02; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Shared helpers

`go/flex_harness_test.go`: `harnessEndpoint`, `inspectionURI`, `isFlex`,
`skipFlexRefusal`, `execOrSkipFlex`, `skipFlexStatement` and `skipFlexPlan`.
`rawClient` (`sql_integration_test.go`) uses `inspectionURI`, and
`inspectionSnapshot` (`snapshot_inspection_test.go`) builds its store in the
connection's mode.

## Refused features

- Live HASH tables: `enableLiveIngest` and `liveSchemaHarness`, which also
  cover `TestStatementTimeoutApplicationOwnedModes`.
- ALTER TABLE: `native_reader`, `shared_snapshot`, `snapshot_compat` (2),
  `snapshot_partition_lease`, `snapshot_rewrite_batch` (2),
  `snapshot_substrait`, `statement_parse_reuse`, `snapshot_source_key`,
  `snapshot_alter_metadata` (2), `snapshot_bound_parameters`,
  `snapshot_catalog_concurrency` and `snapshot_index_lifecycle`.
- Foreign indexes: `snapshot_compat` and `snapshot_import_stream` (2).
- CREATE INDEX: `unmanaged_integration_test.go` expects Flex's message.
- Row IDs beyond 2^53: `snapshot_delta`.

## Fixtures

`unmanaged_aggregate_inputs` (index recreated), `unmanaged_row_filter`
(skip with reason) and `flex_robustness` (deadline, retry timeout and retry
harness).

## Plan assertions

- Sort and aggregate: `snapshot_sort_cap` (both tests),
  `aggregate_runtime_exact` (2), `snapshot_index_aggregate` (3).
- Candidates and projection: `snapshot_candidates` (3),
  `managed_candidate_pages`, `managed_read_memory`, `late_projection`,
  `snapshot_source_key` (late projection; its SQL check moved before the skip).
- Publication and descriptors: `snapshot_directory_index`,
  `snapshot_dirty_descriptor`, `partition_balance`.
- Unmanaged reads: `scan_unmanaged_arrow_nul`, `unmanaged_aggregate_inputs`,
  `unmanaged_full_aggregate` (2), `unmanaged_point_read` (2),
  `unmanaged_projection` (2), `unmanaged_filtered_projection` (2),
  `unmanaged_performance` (2), `unmanaged_statement_index`.

## Verification

1. `gofmt -l` and `go vet ./...`.
2. The changed tests on the Flex test database, with `-v`.
3. The full suite on the Flex test database and on its RAM companion.
4. Record counts, the remaining failures and every skip kind in
   [validation](validation.md).

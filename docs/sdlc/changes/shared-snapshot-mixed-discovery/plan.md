# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/store.go`: `listTables` lists no live tables in a shared view;
  `describeTable` loads descriptors for catalog discovery, and only its call
  lets `hydrateTableMetadata` accept an unmanaged descriptor in a shared view.
- `go/shared_snapshot.go`: the `catalogDescriptorKey` context value.
- `go/connection.go`: GetTableSchema and GetTablesForDBSchema use `describeTable`.
- `go/infoschema.go`: `information_schema.columns` uses it in a bound view.
- `go/statistics.go`: in a bound view, GetStatistics skips omitted tables
  (`statisticsOmitted`) from their descriptor before `getTable`.
- `go/shared_snapshot_discovery_integration_test.go`: the two regressions,
  in the snapshot suite (they need a disposable database).
- `docs/shared-read-snapshots.md`, `docs/unmanaged-tables.md`.

## Order

1. Capture both failures as integration tests and commit them alone.
2. On an EC2 host with a Redis Software 4x QPF fixture, run the tests and a
   Python reproduction of the issues' steps (native library,
   `adbc_driver_manager` 1.13.0) against the unfixed tree: both fail.
3. Apply the fix; rerun both on the fixed tree.
4. Unit-only pass, gofmt and vet, then the complete CI shard layout (four
   snapshot shards, three ordinary shards) on the same host.
5. Independent review. Its follow-up (FK lookup, schema listing,
   `information_schema` and GetStatistics in bound views) adds assertions in
   their own commit first, run on the unfixed tree, then the fix, then the
   complete layout again on the final commit.

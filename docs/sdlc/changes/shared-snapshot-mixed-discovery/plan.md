# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/store.go`: `listTables` lists no live tables in a shared view;
  `hydrateTableMetadata` accepts unmanaged descriptors for catalog discovery.
- `go/shared_snapshot.go`: `catalogDescriptorContext` / `catalogDescriptorOnly`.
- `go/connection.go`: GetTableSchema and GetTablesForDBSchema use that context.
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

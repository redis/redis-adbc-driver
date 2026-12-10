# Plan: refuse new `pg_` schema names

Date: 2026-12-09. Status: done locally; review pending. See
[intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Capture the failing behavior first (kept as regression tests):
   - `go/schema_reserved_prefix_test.go`: `createSchema` and
     `validLiveSchemaName` refuse `pg_` names with `42939` in the default and a
     named catalog, without sending a Redis command; case-sensitive prefix.
   - `go/schema_reserved_prefix_integration_test.go`:
     `TestManagedSchemaNamesRefusePgPrefix` (explicit and implicit creation,
     Arrow ingestion modes, rename, no-op drops, quoted upper case),
     `TestLegacyPgSchemaStaysUsable` (a planted pre-change `pg_` schema),
     and on the snapshot fixture `TestLiveSchemaNamesRefusePgPrefix` and
     `TestUnmanagedArrowCreateRefusesPgSchema`.
   - `go/catalog_integration_test.go`: the named-catalog assertions in
     `TestSnapshotCatalogSelectionGenerationAndBoundaries`.
2. Add `stateReservedName`, `refuseSystemSchemaName` and
   `refuseImplicitSystemSchema`; apply them in `createSchema`, `createTable`,
   `putView`, `CREATE SEQUENCE`, unmanaged registration and
   `validLiveSchemaName`; drop the now-unreachable special cases.
3. Update the `CREATE SCHEMA` entry in
   [driver-reference.md](../../../driver-reference.md) and the live schema
   name rule in [live-hash-tables.md](../../../live-hash-tables.md).
4. Verify (see [validation](validation.md)): unit-only pass, gofmt, go vet, the
   new and affected integration tests on a dedicated Redis Software fixture.

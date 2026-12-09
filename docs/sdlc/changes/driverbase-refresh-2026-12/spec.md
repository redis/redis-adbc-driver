# driverbase-go refresh: specification

Date: 2026-12-09. See [intent](intent.md) and [plan and evidence](plan.md).

## Module pins

`go/go.mod` requires `driverbase` and `testutil` at
`v0.0.0-20261208210242-7b9c174d19f1`. No other requirement changes:
upstream's own go.mod moves only to arrow-go v18.9.0, which the driver
already requires. `go/go.sum` gains the new sums, fetched with
`GOSUMDB=sum.golang.org` verification, and drops the old ones.

## GetObjects table types (#257)

`connectionImpl.GetTablesForDBSchema(ctx, catalog, schema, tableFilter,
columnFilter, tableTypes, includeColumns)`, and `snapshotObjects`, which
forwards to it under the GetObjects snapshot pin:

- A nil or empty `tableTypes` keeps every kind, as before.
- Otherwise a relation is kept only if its kind (`TABLE`,
  `MATERIALIZED VIEW` or `VIEW`) is an exact, case-sensitive element of
  `tableTypes`. That is the `slices.Contains` match that driverbase's
  `EnumerateObjects` post-filter still applies, so GetObjects results do not change.
- Views are not listed unless `VIEW` is requested. Tables are not listed
  unless `TABLE` or `MATERIALIZED VIEW` is: table metadata decides between those two.
- Filtering happens before the per-relation describe, so with columns
  requested, unrequested kinds are no longer described. Catalog,
  schema-validation, temporary-schema and snapshot-pin handling are unchanged.
  Listing a missing schema returns no names and no error, so skipping a
  listing removes only its transport-error surface.

`connectionImpl.GetObjects` calls `driverbase.EnumerateObjects` with
concurrency -1, the `ConnectionBuilder` default the previous wrapper
connection used, and the connection's allocator. Pin binding, validation
after enumeration and reader release on error are unchanged.

## C bridge (#258)

- `go/pkg/driver.go` is unchanged. It is now the pinned template plus
  `go/pkg/driver_local.patch` without the `BindStream` hunk: the template has
  `reader := rdr.(array.RecordReader); defer reader.Release()` itself.
  `go run ./internal/cmd/ffitemplate` enforces this.
- Ownership is unchanged and released once. The bridge releases its imported
  reference after `BindStream` returns, on success and on error.
  `statementImpl.BindStream` retains its own reference before clearing an old
  binding, and refusals retain nothing.
- `StatementImplBase.Bind`/`BindStream` no longer release their argument. The
  driver overrides both and never calls the base versions, so this has no
  effect here. The C `Bind` bridge still releases its imported batch with
  `defer rec.Release()` from the template.

## Cancellation (#253)

`driverbase.StatementImpl` now embeds `StatementCanceler`.
`statementImpl.Cancel` (depth 0) shadows `StatementImplBase.Cancel` (depth 1),
and `NewStatement` still returns `*statementImpl` directly, so the
AdbcStatementCancel type assertion reaches the driver's own Cancel. Behavior
is unchanged.

`driverbase.NewStatement`'s wrapper now exposes Cancel, so the comment in
`connectionImpl.NewStatement` that gave hidden Cancel as the reason to skip it
was stale. The comment now says what the wrapper still hides: the concrete
`*statementImpl`, which tests assert, and any optional interface outside
`StatementImpl`. The driver still returns the statement directly.

## Acceptance

- Build, vet (including the `driverlib` and `driverlib,duckdb` tags),
  `gofmt -l`, the unit pass, `make build adbc-cli`, the ffitemplate check,
  `genfunctions -check` and the strict-pointer `driverlib` bridge gate pass.
- A new integration test, `TestGetTablesForDBSchemaTableTypes`, passes on
  verified Software. It covers all table-type filters, with and without
  columns, and through GetObjects. It fails when the filter is not pushed down.
- The default Software suite passes on a fixture with verified 4x QPF.

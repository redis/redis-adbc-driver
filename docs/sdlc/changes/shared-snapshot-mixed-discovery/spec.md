# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

- **Live tables in a bound view.** `store.listTables` returns no names for a
  live schema (`redis_live` or a named live schema) when the context is a
  shared read view, before reading the live registry. Every enumeration that
  goes through it (GetObjects, constraint-target lookup, information_schema
  and pg_catalog) therefore lists no live tables. Live schemas are still listed,
  without tables. `store.liveTable` keeps its refusal, so GetTableSchema and
  SQL on a live table fail with `NOT_IMPLEMENTED` as before. Outside a bound
  view nothing changes.
- **Unmanaged descriptors in a bound view.** GetTableSchema and the column pass
  of GetObjects load descriptors with `catalogDescriptorContext`. In that
  context, `hydrateTableMetadata` accepts an unmanaged descriptor inside a
  shared view. The descriptor comes from the pinned root and is still checked by
  `validateSnapshotDescriptor` (`validateUnmanagedDescriptor`); no application
  index or source HASH is read. Every other load in a shared view, including
  statement planning through `getTable` for SELECT, ExecuteSchema and parameter
  schema discovery, keeps the refusal `shared read snapshots is not supported
  for unmanaged tables`.
- **Unchanged.** Managed tables, views and imported copies; refusals of
  writes, partitions and temporary objects in a bound view; live and unmanaged
  behavior on unbound connections. No storage format change.

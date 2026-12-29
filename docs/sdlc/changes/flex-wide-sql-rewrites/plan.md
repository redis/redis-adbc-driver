# Implementation and verification

1. Add paired SQL fixtures for table creation from a query, column type
   rewrites, adding an index to an unindexed column, and materialized-view
   creation and refresh.
2. Enable the existing staged row writer for these statements.
3. Verify that a failed refresh preserves the previous contents. Exercise
   the existing writer fences, DML rollback, and the utility packet limit.
4. Run the targeted 256 MiB probes and the broad pgdiff sweep. Record the
   results and update MOD-22441 after merge.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

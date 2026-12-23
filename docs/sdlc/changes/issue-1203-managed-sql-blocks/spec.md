# Managed SQL block specification

The first DML statement pins the base snapshot for the block. Ordinary DML to
each permanent managed table adds a private table delta to the same workspace.
Queries in the block see staged changes to every target. Another reader using a
managed snapshot sees a consistent committed version across tables.

Commit seals the changed descriptors and publishes them through one catalog-root
update. The publication checks the original versions of all managed dependencies.
A version conflict returns SQLSTATE `40001` and leaves the competing commit
intact. Rollback, statement failure, and connection close discard the workspace.

Publishing a write to one table retains the existing undo handle behavior.
A commit that changes multiple tables issues no new undo handle. A target with
zero changed rows keeps its original descriptor and any prior undo record,
while its original version still participates in conflict checks.

See the [request](intent.md), [implementation plan](plan.md), and
[managed SQL block documentation](../../../snapshots.md#managed-sql-blocks).

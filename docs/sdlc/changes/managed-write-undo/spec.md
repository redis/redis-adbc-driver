# Managed write undo specification

The [request](intent.md) is implemented through automatic per-table retention
and the ADBC `undo` statement action. A single-table SQL DML write or append to
an existing managed table retains the descriptor that immediately preceded its
publication. The native metadata graph owns one additional reference per table.
This holds the old descriptor and its data/index edges without pinning a
catalog generation. An ordinary write exposes its handle through
`adbc.redis.undo_handle` or the unset `adbc.redis.operation_handle`.

The handle identifies the table and the requested commit. The record tracks
the committed native value owner. Catalog admission, root CAS, and rebase
dependency checks cover concurrent publications. Parallel append records the
predecessor from the root it actually replaces. Compaction advances the tracked
owner only when it starts from that exact version.

Undo uses the handle to stage the prior descriptor and publish a new generation.
It leaves other catalog entries and counters at their current versions. Undo,
superseding writes, and table deletion retire the automatic reference. The
explicit `commit_with_undo` action continues to use a time-limited catalog pin.

### SQL interface

`CALL redis_adbc.undo(handle)` invokes the same guard and publication path as
the ADBC action. The procedure accepts a text handle as a SQL expression or
bound argument. `SHOW redis_adbc.undo_handle` and `current_setting` expose the
last eligible committed handle on the current connection. The setting is
read-only. Restoring from a saved handle on another connection uses the same
same-table conflict proof.

### Returning the committed handle

An ordinary single-table managed DML statement can include a standalone
`redis_adbc.undo_handle()` item in its `RETURNING` list. Planning exposes a
text column. Execution fills that column after publication succeeds, with
the same handle on every affected row of that write. Empty results have no
handle row. The SQL procedure uses the same stale-version check for handles
obtained through `RETURNING`.

### Same-table SQL block

`BEGIN` and `START TRANSACTION` open a connection-local block for ordinary
SQL writes to one permanent managed table. The first DML pins a base snapshot
and creates a private workspace. Later writes and queries see its staged rows.
Independent readers keep seeing committed data.

`COMMIT` or `END` uses snapshot publication to validate dependencies and
install all writes together. A stale table version returns `40001` and closes
the block. A successful commit records one rolling undo handle for the complete
block. `ROLLBACK`, `ABORT`, connection close and SQL execution failures discard
the private changes.

See the [implementation plan](plan.md) and [user-facing API](../../../snapshots.md#undo-a-committed-managed-write).

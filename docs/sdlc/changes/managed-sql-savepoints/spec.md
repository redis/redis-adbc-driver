# Managed SQL savepoint specification

`SAVEPOINT name` seals a private checkpoint of the current workspace.
`ROLLBACK TO [SAVEPOINT] name` restores the most recent checkpoint with that
name, retains it for reuse, and discards newer checkpoints and writes. A
failed statement can recover through a retained checkpoint.

A later statement branches from the restored workspace using the block's
original pinned base. The restored metadata carries the earlier read set and
table writes. Commit publishes one root under the existing version checks.
A change to a surviving dependency causes SQLSTATE `40001`.

See the [request](intent.md), [implementation plan](plan.md), and
[savepoint documentation](../../../snapshots.md#savepoints).

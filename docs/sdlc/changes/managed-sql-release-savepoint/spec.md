# Managed SQL savepoint release specification

`RELEASE [SAVEPOINT] name` resolves the most recently created matching name
in the active managed block. It removes that name and any newer savepoints.
The current workspace, staged writes, and conflict dependencies stay active.
An older savepoint that shares the released workspace keeps its reference.

Unreferenced private checkpoints are discarded. If the active workspace is
still sealed, the next statement forks from it and then releases the old
lease when no named savepoint uses it.

See the [request](intent.md), [implementation plan](plan.md), and
[SQL savepoint documentation](../../../snapshots.md#savepoints).

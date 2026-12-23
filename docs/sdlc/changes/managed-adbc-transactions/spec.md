# ADBC transaction specification

A connection configured for managed tables can disable autocommit using
`adbc.connection.autocommit=false`. Ordinary SQL shares the existing private
managed workspace. ADBC commit checks the original dependencies and atomically
publishes all writes. A conflict returns SQLSTATE `40001` and discards the
pending transaction. ADBC rollback discards pending writes.

Commit and rollback leave manual mode active. Enabling autocommit commits the
pending work and changes the mode only on success. Close discards uncommitted
work. Live and unmanaged writes use their existing autocommit paths.

See the [request](intent.md), [implementation plan](plan.md), and
[ADBC manual transaction documentation](../../../snapshots.md#adbc-manual-transactions).

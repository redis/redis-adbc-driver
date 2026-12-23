# Managed transaction isolation specification

Transaction modes are set at block start or before the first statement
that reads or stages data. Session defaults apply to subsequent managed
blocks and ADBC manual transactions.

Read committed refreshes the committed statement snapshot and carries
forward private writes and their dependencies. Repeatable read retains the
first data snapshot. Serializable additionally requires an unchanged
committed catalog root for a write transaction to publish. A failed
conflict check returns SQLSTATE `40001`.

Read-only transactions reject write statements and sequence mutations
with SQLSTATE `25006`. Live and unmanaged table sources are outside the
explicit isolation and read-only contract.

See the [request](intent.md), [implementation plan](plan.md), and
[isolation and access modes](../../../snapshots.md#isolation-and-access-modes).

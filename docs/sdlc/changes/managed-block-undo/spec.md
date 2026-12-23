# Managed block undo specification

A SQL commit that changes multiple managed tables returns one text handle
when executed as a query. The session setting and statement option also expose
the handle. Existing single-table undo handles keep their format.

Publication retains one prior descriptor per changed table under the same
commit identity. A restore validates the handle's table membership and the
current version of each member before using one private workspace. Publication
checks every version dependency. Success restores all previous descriptors
and consumes the handle. A superseded member returns SQLSTATE `40001`.

See the [request](intent.md), [implementation plan](plan.md), and
[managed SQL documentation](../../../snapshots.md#managed-sql-blocks).

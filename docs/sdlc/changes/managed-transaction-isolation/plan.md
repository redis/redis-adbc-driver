# Managed transaction isolation implementation plan

1. Parse and track isolation and access modes for current and future
   managed transactions.
2. Reuse the staged workspace for pinned reads. Refresh read-committed
   statement snapshots and carry forward guarded private writes.
3. Enforce read-only execution and serializable commit fencing. Verify
   peer visibility, conflicts, and live/unmanaged mode boundaries.

See the [request](intent.md) and [specification](spec.md).

# Managed write undo implementation plan

1. Reuse the statement operation options for capture and undo. Validate the
   supported write shape before SQL or Arrow execution.
2. Retain the preimage in the same Redis control operation that commits the
   write. Restore just the prior table descriptor through ordinary publication.
3. Verify cross-connection undo, stale writes, concurrent publication, Arrow
   append, compaction and GC on Redis Software with verified 4x QPF.
4. Capture the prior native descriptor during ordinary publication, including a
   rebased parallel append. Keep one owned reference per table and release it
   on supersession, deletion or undo. Verify that automatic retention leaves
   catalog capacity available across writes to many tables.
5. Expose the shared undo path as a PostgreSQL-style SQL procedure and add a
   read-only session setting for handle retrieval. Verify SQL-only use, bound
   parameters, SQLSTATE `40001`, and existing transaction control behavior.
6. Project the version-specific handle directly from DML `RETURNING` after
   managed publication. Verify result schemas, all four DML forms, empty
   results, refused writes, and stale handles.
7. Record the exact handle of one managed SQL write in an explicit block.
   Reuse the same undo publication for `ROLLBACK` and `ABORT`. Verify block
   boundaries, visibility before rollback, stale conflicts, rejected writes,
   and unknown publication outcomes.
8. Advance the block's undo fence across guarded same-table publications
   while retaining the original descriptor. Verify the two-update transfer,
   intervening and racing writes, compaction, and ambiguous continuations.

9. Stage same-table SQL writes in one private snapshot workspace and publish
   once at commit. Verify peer visibility, same-table commit conflicts,
   unrelated writes, rollback, failure cleanup and connection close.

See the [request](intent.md), [specification](spec.md), and [verification](verification.md).

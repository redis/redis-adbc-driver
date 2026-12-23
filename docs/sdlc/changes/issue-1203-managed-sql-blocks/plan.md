# Managed SQL block implementation plan

1. Stage a private delta for each target as it is first written. Validate target
   ownership before staging and restrict metadata changes to the admitted targets.
2. Restore table descriptor references for zero-row targets and retain their
   conflict dependencies. Reuse existing atomic publication and rebase.
3. Verify visibility with a second connection, conflict on each target, rollback,
   failure and close, and preservation of single-table undo behavior. Run the
   integration checks on Redis Software with verified active 4× QPF.

See the [request](intent.md) and [specification](spec.md).

## Verification

- The two-connection integration tests verified private writes, one committed
  snapshot across both tables, and a reader pinned before commit retaining both
  old versions. An unrelated write survived publication.
- Conflicts on each target returned SQLSTATE `40001` and preserved the peer
  write. The second target also conflicted when the peer changed it before the
  block first wrote to it.
- Rollback, constraint failure, and connection close discarded the whole
  workspace. Reclamation kept the committed manifest valid after a no-op target,
  and the prior undo handle for that table remained usable.
- Focused integration passed on Redis Software 8.8 RAM, Flex v2, and Cluster API
  with verified active 4× QPF. RAM and Cluster API ran under the race detector.

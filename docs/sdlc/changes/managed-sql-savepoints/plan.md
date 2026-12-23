# Managed SQL savepoint implementation plan

1. Parse savepoint control and keep a connection-local stack of sealed
   private checkpoints.
2. Branch metadata using shared immutable table segments and retain the
   original base version for publication. Release discarded workspace leases.
3. Verify multi-table rollback and commit, conflict detection before and
   after a checkpoint, recovery after SQL failure, and regular block behavior.

See the [request](intent.md) and [specification](spec.md).

## Verification

- Tests covered retaining earlier changes across both tables, repeated and
  nested rollback, recovery from a constraint error, and post-commit undo
  of the surviving changes.
- A peer write to a surviving target rejected commit with SQLSTATE `40001`.
  A write to a discarded target survived the block's commit. A working
  copy also committed across an unrelated catalog change, and its data
  references remained valid after reclaiming retired generations.
- Focused integration passed on Redis Software RAM, Flex v2, and Cluster API
  with verified active 4× QPF. RAM and Cluster API ran under the race detector.
  The Go unit suite, vet, and Redis function inventory check passed.

# Managed SQL savepoint release implementation plan

1. Parse both release spellings and remove the matching checkpoint and its
   descendants from the savepoint stack.
2. Preserve the active workspace and older aliases during cleanup.
3. Verify multi-table commit, stale writes, repeated names, nested release,
   failed blocks, and checkpoint lease retirement.

See the [request](intent.md) and [specification](spec.md).

## Verification

- Tests confirmed that writes staged after a released savepoint remain private
  until commit and that a peer write to one of those tables returns SQLSTATE
  `40001` with no partial publication.
- Tests covered removing newer savepoints, restoring older shared and
  duplicate names, recovering from a failed block, and releasing the last
  lease for a checkpoint after continuing from it.
- Focused integration passed on Redis Software RAM, Flex v2, and Cluster API
  with verified active 4× QPF. RAM and Cluster API ran under the race detector.
- The Go unit suite, vet, Redis function inventory check, and diff checks passed.

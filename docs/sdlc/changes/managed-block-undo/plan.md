# Managed block undo implementation plan

1. Retain all changed table descriptors in the existing publication and return
   one handle from SQL commit.
2. Validate the complete membership and reuse guarded snapshot publication to
   restore every descriptor.
3. Verify the SQL result, cross-connection restore, stale members, concurrent
   publication, and single-table compatibility on verified Redis Software.

See the [request](intent.md) and [specification](spec.md).

## Verification

- SQL commit returned one text handle with the planned schema. A second
  connection restored both tables with that handle and preserved an unrelated
  write.
- Tests refused stale handles after writes to either member, a partial handle,
  reuse after a successful restore, and a competing commit at the publication
  fence.
- Focused integration passed on Redis Software RAM, Flex v2, and Cluster API
  with verified active 4× QPF. RAM and Cluster API ran under the race detector.
  The Go unit suite, vet, and Redis function inventory check also passed.

# Implementation and checks

1. Reproduce the same `CREATE TABLE` on RAM and capped Flex with an available
   retired snapshot index.
2. Share the existing snapshot collector across final publication and early
   private append index creation. Report confirmed drops to the caller.
3. Check the successful SQL path, the pinned and fully occupied failure
   paths, application index preservation, and uncertain append index replies.
4. Run the native ADBC suites and record any remaining resource refusals.

See the [intent](intent.md) and [specification](spec.md).

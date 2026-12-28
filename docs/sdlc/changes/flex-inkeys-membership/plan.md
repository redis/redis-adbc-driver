# Implementation and verification

1. Replace the size-based negative membership inference with a bounded proof
   from the application index. Share the proof with retained capture.
2. Keep Flex live-table predicate filtering on authoritative HASHes and remove
   the obsolete read-side size function from the generated inventory.
3. Check both sides of 8 MiB on RAM and Flex, including direct and full scans,
   source filters, binary keys, managed refresh, partitions and write guards.
   Exercise incomplete, refused and over-budget proofs in unit tests.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

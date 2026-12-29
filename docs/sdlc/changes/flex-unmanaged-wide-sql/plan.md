# Implementation and checks

1. Reproduce the wide UPDATE and large-index point SELECT against verified
   RAM and Flex fixtures.
2. Use a bounded, watched size proof after the atomic size check exhausts
   its budget. Cover source mutation during measurement and oversized HASHes.
3. Expand the single-reply membership proof for point reads. Verify the
   returned row and a HASH filtered out by the same application index.
4. Run focused Go checks and the complete native ADBC suite on both backends.

See the [intent](intent.md) and [specification](spec.md).

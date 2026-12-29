# Implementation and verification

1. Compare the same managed INSERT, UPDATE and MERGE on RAM and Flex.
2. Add the SQL-only scratch path behind the existing row-write owner fence.
3. Verify expired or invalid row images and wrong writer tokens cannot
   publish an image. Check the old utility packet limit and the ordinary
   batch path.
4. Run the broad pgdiff sweep and targeted 256 MiB probes, then report the
   results in one PR. Update MOD-22441 after merge.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

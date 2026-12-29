# Implementation and verification

1. Reproduce the same tuple predicates against a filtered 4,099-document
   application index on RAM and Flex.
2. Extend exact-key discovery with the tuple key ordinal. Verify that
   computed left operands and NULL key values retain ordinary planning.
3. Run the broad paired sweep, targeted 256 MiB probes, focused membership
   tests, and a direct INKEYS control on both backends.
4. Merge one validated PR and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

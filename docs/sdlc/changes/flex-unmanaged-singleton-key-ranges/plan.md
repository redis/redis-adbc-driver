# Implementation and verification

1. Compare ordered reads and aggregates using singleton ranges against
   the same filtered 4,098-document application index on RAM and Flex.
2. Add the singleton proof to the exact-key planner and test leading,
   nested, nullable, and padded bounds. Check that an earlier or
   intervening expression is outside the proof.
3. Run the broad sweep and the 256 MiB unmanaged probes, plus focused
   membership tests and a direct native INKEYS control on both backends.
4. Merge one validated PR and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

# Implementation and verification

1. Compare ordered reads and aggregates for five literal row predicates
   on the same 4,099-document filtered index.
2. Use the scalar leading key comparison for discovery and verify that
   NULLs and short-circuit evaluation remain intact.
3. Run the broad paired sweep, targeted 256 MiB probes, focused tests,
   and the native INKEYS control on both backends.
4. Merge one validated PR and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

# Implementation and verification

1. Run the same scalar and row-subquery predicates on RAM and 256 MiB
   Flex against a filtered application index.
2. Derive keys through bounded scalar subquery resolution. Check
   NULL, intermediate expression evaluation, and cardinality errors.
3. Run the expanded broad and 256 MiB differential suites, focused Go
   tests, and the native INKEYS control.
4. Merge one validated PR and post the results to MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

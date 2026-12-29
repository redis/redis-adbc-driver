# Implementation and verification

1. Reproduce the same Boolean predicates on RAM and 256 MiB Flex
   using ordered reads and aggregates over a filtered Search index.
2. Extend the existing exact-key proof and add checks for NULL and
   the evaluation order of surrounding expressions.
3. Run the broad sweep and 256 MiB corpus on both backends, and
   repeat the native INKEYS control.
4. Merge one validated PR and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

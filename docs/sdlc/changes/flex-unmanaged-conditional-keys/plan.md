# Implementation and verification

1. Reproduce ordered-read and aggregate differences on the same
   filtered application index on RAM and Flex.
2. Extend the existing key proof to conditional predicates with
   bounded branches. Add unit cases for unbounded and nullable guards.
3. Check volatile branch ordering, the broad RAM/Flex sweep, the
   256 MiB probes, and the native INKEYS control.
4. Merge one validated PR and post the results to MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

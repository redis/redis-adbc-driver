# Implementation and verification

1. Reproduce the array, scalar and tuple subquery, and exact LIKE
   differences on RAM and 256 MiB Flex.
2. Share the fixed-text proof across the relevant comparisons and
   check NULL and evaluation-order behavior.
3. Run the expanded broad sweep and 256 MiB corpus, focused Go tests,
   and the native INKEYS control.
4. Merge one validated PR and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

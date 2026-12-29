# Implementation and verification

1. Compare filtered rows and aggregates from large IN, ANY, and
   correlated EXISTS predicates using the same filtered application
   index and managed subquery sources.
2. Reuse the existing exact-key membership batches for bounded subquery
   results. Check the byte, row, and evaluation-safety limits.
3. Run the expanded broad sweep and the relevant 256 MiB probes, plus
   the native INKEYS control and focused tests on both backends.
4. Open and merge one PR once checks pass and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

# Implementation and verification

1. Compare ten negated and quantified SQL subquery shapes as ordered
   reads and aggregates on RAM and 256 MiB Flex.
2. Reuse the membership and scalar equality ALL proofs with the
   original subquery. Cover empty and nullable bodies and volatile
   SQL evaluation with regression probes.
3. Run the expanded broad sweep, the 256 MiB corpus, and the native
   INKEYS control on both backends.
4. Merge one validated PR and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

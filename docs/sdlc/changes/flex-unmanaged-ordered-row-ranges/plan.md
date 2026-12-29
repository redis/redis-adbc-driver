# Implementation and verification

1. Compare ordered reads and aggregates using the same row predicates
   against a filtered 4,099-document application index.
2. Extend singleton key discovery to paired row bounds. Check rejection
   of non-leading, nullable, and different endpoints.
3. Verify tail evaluation and short-circuiting, then run the broad
   RAM/Flex sweep, the 256 MiB probes, and the native INKEYS control.
4. Merge one validated PR and post the results to MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

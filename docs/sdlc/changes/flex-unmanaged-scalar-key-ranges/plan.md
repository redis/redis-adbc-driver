# Implementation and verification

1. Compare the same SQL range predicates on RAM and 256 MiB Flex
   using a filtered application index.
2. Extend singleton range proof to use bounded scalar endpoints
   and exercise NULL, wrong endpoints, and evaluation order.
3. Run the broad sweep, 256 MiB corpus, and native INKEYS control
   on both backends.
4. Merge one validated PR and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

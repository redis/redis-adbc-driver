# Implementation and verification

1. Reproduce ordered-read and aggregate differences against one
   filtered application index on RAM and 256 MiB Flex.
2. Extend exact-key array planning for equality ALL and negated
   inequality. Cover mixed arrays, NULL, and empty arrays.
3. Run the expanded broad sweep and 256 MiB corpus, check evaluation
   order with SQL sequences, and repeat the native INKEYS control.
4. Merge one validated PR and post the results to MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

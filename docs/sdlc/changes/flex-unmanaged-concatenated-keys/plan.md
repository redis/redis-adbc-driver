# Implementation and verification

1. Compare the same text-key equality predicates on RAM and 256 MiB Flex
   using a filtered application index.
2. Invert fixed text concatenations and cover NULL, incompatible types,
   nonmatching text, and earlier and later expressions.
3. Run the broad sweep, 256 MiB corpus, and native INKEYS control on
   both backends.
4. Merge one validated PR and update MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

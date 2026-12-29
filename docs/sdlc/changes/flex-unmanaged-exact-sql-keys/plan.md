# Implementation and verification

1. Run the same six SQL expressions against a filtered application index
   with 4,099 documents and a 9 MiB HASH.
2. Extend the existing exact-key collector and test rejection of casts and
   patterns whose SQL semantics allow other physical keys.
3. Run the broad RAM and Flex comparison and the unmanaged probes on
   256 MiB Flex. Check native INKEYS and focused membership tests on both
   backends.
4. Publish the results in one PR and update MOD-21916 after merge.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

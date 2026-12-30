# Implementation and verification

1. Reproduce the native wide-HASH misses and a rejected match-all reply
   against RAM and Flex with a controlled Search result limit.
2. Check whether offsets, aggregate cursors or a narrower search can prove
   app-index membership on the actual fixtures.
3. Verify exact-cap inventories and above-cap positives, and leave unresolved
   keys as errors. Cover a filtered-out HASH with the same integer value.
4. Run Redis Software integration on both backends, the 256 MiB corpus,
   the broad SQL corpus, Go tests, and vet.

See the [intent](intent.md), [contract](spec.md), and [validation](validation.md).

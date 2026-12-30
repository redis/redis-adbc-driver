# Implementation and verification

1. Seed a filtered 16,384-document application index on verified Redis
   Software RAM and Flex, and compare native INKEYS and match-all replies.
2. Remove the fixed SQL proof ceiling and preserve complete-response checks.
3. Exercise both SQL read paths and the UPDATE read phase, including a
   FILTER-excluded HASH and a positive control with a second index prefix.
4. Run focused Go checks, the broad differential corpus and the 256 MiB
   differential corpus. Record actual results before merging.

See the [intent](intent.md), [contract](spec.md) and [validation](validation.md).

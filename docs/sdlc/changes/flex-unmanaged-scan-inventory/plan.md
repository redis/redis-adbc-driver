# Implementation and verification

1. Reproduce ordinary scans that hit the proof limit on a filtered
   application index on RAM and 256 MiB Flex.
2. Switch to a validated full key inventory for one bounded proof.
   Cover duplicates, previously returned keys, scope, and invalid
   inventory responses.
3. Run the broad and low-memory suites, focused Go tests, and native
   INKEYS controls.
4. Merge the driver change and link validation to the Jira issues.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

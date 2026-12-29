# Implementation and verification

1. Reproduce physical rekeys with wide rows and data-modifying CTEs on
   the merged driver against RAM and Flex.
2. Reuse fenced staging in the shared table rewrite and the CTE dispatcher.
3. Check duplicate-name handling, clean retries and pinned row visibility.
   Check that an outer SQL error rolls back a wide CTE write.
4. Run the broad paired sweep and targeted 256 MiB probes and publish the
   validation in one PR. Update MOD-22441 after merge.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

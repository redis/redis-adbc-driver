# Implementation and verification

1. Compare ordered reads and aggregates using 130-key IN and ANY
   predicates against a filtered application index.
2. Separate bounded singleton INKEYS requests from miss resolution.
   Resolve the complete explicit set before handing rows to the SQL
   executor.
3. Verify that misses in different request batches share one proof and
   that an existing HASH excluded by the index stays excluded. Run the
   broad sweep and 256 MiB probes against merged #1240.
4. Open one PR, merge when checks pass, and post the validation to
   MOD-21916.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

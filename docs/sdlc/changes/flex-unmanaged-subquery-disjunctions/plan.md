# Implementation and verification

1. Reproduce row and aggregate differences for correlated EXISTS, IN under
   OR, and guarded combinations with the merged #1234 driver.
2. Compose key sets using the existing decorrelation and membership plans.
   Cover short-circuiting of errors and sequence calls, NULL guards, and
   the early-read budget.
3. Validate at the existing membership proof limit and run the same broader
   corpus on verified RAM and Flex fixtures for both builds.
4. Compare upstream behavior with MOD-21916 and file a Jira issue only for a
   previously untracked server defect.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).

# Verification plan

1. Compile the test harness and run fixture-independent checks.
2. Reproduce the ACL and snapshot-routing cases against the authorized disposable Terra Flex endpoint.
3. Run the reset suites sequentially. Preserve original failures and distinguish fixture prerequisites, Flex feature refusals, and unexpected results.
4. Verify both primaries are empty at the end of the run and record sanitized results.

[Intent](intent.md) · [Specification](spec.md)

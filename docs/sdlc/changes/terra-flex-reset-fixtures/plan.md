# Verification plan

1. Compile the test harness and run fixture-independent checks.
2. Reproduce the ACL and snapshot-routing cases against the authorized disposable Terra Flex endpoint.
3. Run the reset suites sequentially. Preserve original failures and distinguish fixture prerequisites, Flex feature refusals, and unexpected results.
4. Verify both primaries are empty at the end of the run and record sanitized results.
5. Fix #1258 on current `main` and replay both direct and retained refresh, including source preservation, prepare visibility, and resume after source removal.
6. Replay affected routing, interruption, timeout, and cleanup cases on Terra Flex. Record selected cases and any remaining failures in the PR validation record.

[Intent](intent.md) · [Specification](spec.md)

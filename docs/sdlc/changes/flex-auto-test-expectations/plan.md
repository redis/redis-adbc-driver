# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/flex_harness_test.go`: `flexSemiWholeBuilds`.
- `go/semijoin_cost_integration_test.go`, `go/semijoin_joined_integration_test.go`,
  `go/semijoin_parallel_integration_test.go`, `go/semijoin_residual_integration_test.go`,
  `go/sql_integration_test.go`: the Flex mode expectation next to each
  default-mode plan assertion.
- `go/semijoin_build_integration_test.go`: `visitTestPlan` and
  `testVisitSelectRows` take the mode from the harness connection.
- `go/semijoin_shared_scan_integration_test.go`,
  `go/semijoin_flex_keyed_integration_test.go`,
  `go/semijoin_parallel_build_integration_test.go` (from #826, after a merge
  of `main`): the new `visitTestPlan` signature.
- `go/acl_software_integration_test.go`, `go/acl_integration_test.go`:
  `searchOnFlex`.
- `go/flex_detect_integration_test.go`: `TestACLFlexDetection`'s expected mode.

## Order

1. Start dedicated fixtures, each in its own Compose project and ports: a
   one-shard Software Flex database (`flex-setup.sh`) and a three-shard
   Software RAM database (`software-setup.sh`). Verify 4x QPF on both.
2. Run the nine tests on `main` on the Flex fixture, with the management API
   variables set, to reproduce the failures and separate the ACL setup
   failure from the test failures.
3. Read `semiJoinState`, `wholeBuildByCost`, the Flex keyed build and the ACL
   harness to classify each failure.
4. Change the tests; run them on both fixtures.
5. Disable the Flex rule in `semiJoinState` in a throwaway build, to check
   that the Flex expectations detect the default-mode plans.
6. gofmt, `go vet`, unit-only pass, docs check.

## Remaining work

- Inventory the rest of the `REDIS_URI` suite on a Flex database. No
  documented procedure or CI job runs it there, and other tests of
  default-mode plans may fail the same way.

# Plan

2026-12-05; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

Only `_test.go` files in `go/`, in three groups that share no file:

- **A** (defaults, constraints, comments, keys): `comments`, `constraints`, `creationzone`, `declaration`, `default_timing`, `defaults`, `funcs`, `nan`, `pkey` and `scope` `_integration_test.go`. `default_repairs` and `lengths` are unchanged.
- **B** (scans, projections, aggregates): `aggregate_compact_integer`, `narrow_scan`, `numeric_not_equal`, `partition_retained_capture`, `rowvalue`, `scalar_aggregate_scan`, `scan_projection`, `shared_scan`, `snapshot_statistics_presence`, `substrait`, `tag_exactness`, `timeout`, `timetz` and `wide_fetch` integration tests. Two local helpers: `flexBStreamTable` and `flexBExpectBatches`. `distinct_aggregate` is unchanged.
- **C** (DDL lifecycle, renames, ACLs): `acl`, `adopt`, `issues_101_105`, `rbac`, `sql_index_quoted`, `sql_integration`, `stale_rows` and `temp` tests.

## Order

1. List the refusal sites (`execOrSkipFlex`, `skipFlexStatement`, `skipFlexRefusal`) of the 75 tests from #842, with the test around each site.
2. For each group, on a dedicated EC2 host with its own Software Flex and RAM fixtures (4x QPF verified on both):
   - run the group's tests unchanged on Flex (the baseline);
   - classify each test as S (setup) or O (operation), as [spec](spec.md) defines;
   - write the Flex paths;
   - run the group on Flex and on RAM.
3. Combine the three commits on one branch from `main`. `gofmt -l`, `go vet .` and a compile-only test run.
4. Run the whole root package on a fresh Flex fixture with #841's suite runner (`go/flex-uri-suite.sh` and its known-failures check, copied into the run's tree, not part of this change), and on a RAM fixture.
5. Record the results in [validation](validation.md).

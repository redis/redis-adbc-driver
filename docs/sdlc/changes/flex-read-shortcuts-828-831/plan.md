# Plan

2026-12-04. See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

| File | Change |
|---|---|
| `go/catalog_functions.go` | #828: `snapshotRelation`, `snapshotRelationBytes`; per-segment index sizes |
| `go/empty.go` | #829: `inSetNeverMatches` and its package note |
| `go/query.go` | #829: the check in `planWhere`; #831: no baseline promotion in Flex mode |
| `go/grouping.go` | #830: `indexable` mirrors `indexAggregate` |
| `go/grouping_indexable_test.go` | #830 unit regression |
| `go/flex_read_shortcuts_integration_test.go` | #828–#831 integration regressions, both modes |
| `docs/driver-reference.md`, `docs/redis-flex.md` | Relation sizes, grouping sets, candidate and empty-set reads |

## Order

1. Regression tests, committed alone (`36be49ce`), so they can run on the base.
2. Fixes (`51005a42`).
3. On three dedicated EC2 hosts:
   - Flex fixture, base + tests: focused tests, then the full root package;
   - Flex fixture, fixes: the same;
   - RAM Software: focused tests before and after on one fixture, then the CI
     layout (four snapshot shards, then three ordinary shards).
4. Record results in [validation](validation.md); terminate the hosts.

## Follow-ups

- `pg_stat_user_tables` (`go/pgcatalog.go`) counts each table's rows with an
  FT.AGGREGATE GROUPBY on the table's index, which Flex mode refuses too, and
  which counts only the newest segment of an overlay on RAM.

# Validation

Redis Software 8.8.0 on three shards per database, with verified active 4× QPF,
six Search workers and 32 connections. Flex used 4 GiB RAM and 16 GiB total
capacity.

The expanded corpus matched 17 of 23 cases at merged baseline `10eac3b9` and
23 of 23 after the patch. Both runs completed without infrastructure errors.
The six repros use the same filtered application index with 4,098 indexed
documents, a 9 MiB HASH and an additional HASH excluded by the index filter.

| Case | RAM before and both backends after |
| --- | --- |
| Equality ANY over an explicit TEXT array cast | 9001, 9002 |
| IN with TEXT and VARCHAR casts on its keys | 9001, 9002 |
| OR combining equality ANY with scalar equality | 9001, 9002 |
| Grouped OR as the leading guard of an AND branch | 9001 |
| IS NOT DISTINCT FROM on a single key | 9001 |
| OR combining null-safe equality, a NULL arm and scalar equality | 9001, 9002 |

All six Flex baseline cases returned ADBC `NOT_IMPLEMENTED` because the scan
could not verify an INKEYS miss within its 4,095-document proof limit. The
patched driver uses the existing 16,383-document proof for bounded exact keys.
No case returned the HASH excluded by the application index.

The full native ADBC suite passed 584 tests and three subtests on each backend
before the final refinement that keeps long leading AND chains eligible. The
final revision passed the full Go unit suite, `go vet ./...`, the 23 paired
cases, and focused SQL integration tests on both backends. All 47 pgdiff unit
tests passed.

The focused test exercised a composed predicate against 16,383 indexed
documents. Native singleton INKEYS still returned zero for the 9 MiB HASH on
Flex and one on RAM. The patched SQL returned the expected rows on both
backends. This is the existing
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) behavior. The
differential runs exposed no new server-side issue.

Run the paired repros against verified fixtures with
`make -C go flexdiff FLEXDIFF_ARGS='--filter unmanaged-key-lists'`.
See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

# Validation

2026-12-28 · Redis Software 8.8.0, three primary shards, verified 4× QPF.
The Flex fixture used 4 GiB RAM.

| Case | RAM | Flex |
| --- | --- | --- |
| Baseline `UPDATE live SET extra = 'a longer value' WHERE __key = 'app:seed'` | Passed | Refused at the atomic size-check budget |
| Same UPDATE after the change | Exact value, 9,002 fields and source TTL preserved | Same result |
| Baseline point SELECT for a 9 MiB HASH in a 4,098-document application index | Native INKEYS found the row and SQL returned 91 | Native INKEYS missed the row and SQL refused the oversized membership proof |
| Baseline `SELECT n FROM redis_foreign.app_idx WHERE __key = 'app:2'`, with 16,383 indexed documents | Passed | Native INKEYS missed the row and the driver refused the proof above 4,095 documents |
| Point SELECT after the change, in a 16,383-document filtered foreign index | Returned 91. A nested key under the second prefix was included or excluded according to the index filter. | Same result even though native INKEYS still missed the indexed HASH |
| A concurrent source write during the watched check | SQLSTATE 40001, no driver row mutation | Same result |
| Growth to or beyond the 8 MiB guard | The Flex size-check functions reject this on either backend | Same result |

The stale Flex skip for parallel append versus `ALTER TABLE ADD COLUMN`
was removed. Both backend runs passed all three exclusive-writer cases.
The full native ADBC suite passed 584 tests and three subtests on each
backend. The Go unit suite and `go vet ./...` passed.

Native INKEYS misses remain covered by
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).
We also reproduced a source field named `__key` shadowing the document
key in `FT.AGGREGATE LOAD __key` on both backends. The driver uses
`FT.SEARCH NOCONTENT` document IDs for the membership proof. Jira already
records the shadowing behavior in
[MOD-9418](https://redislabs.atlassian.net/browse/MOD-9418).

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

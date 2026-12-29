# Validation

2026-12-28 · Redis Software 8.8.0, three primary shards, verified 4× QPF.
The Flex fixture used 4 GiB RAM.

| SQL case | RAM before the fix | Flex before the fix | After the fix |
| --- | --- | --- | --- |
| `SELECT n FROM redis_foreign.app_idx WHERE __key IN ('app:2', 'app:2', 'other:nested:excluded', 'other:nested:included', 'outside:scope', NULL) ORDER BY n` | Returned 91 and 92 | Native INKEYS missed the 9 MiB HASH and the driver rejected the 16,383-document index at the 4,095-document scan proof limit | Both returned 91 and 92, once each |
| `SELECT n FROM redis_foreign.app_idx WHERE __key = CAST('app:pad' AS CHAR(8)) ORDER BY n` | Returned 91 and 92 | Returned only 91 | Both returned 91 and 92 |

Focused checks passed on both backends, including a bounded OR with a
non-key residual, a CHAR value in an IN clause, an all-NULL IN clause, and
an UPDATE that affected two indexed keys while preserving the HASH
excluded by the application filter. An index above the proof limit still
fails the fallback before requesting the oversized key list.

The full native ADBC suite passed 584 tests and three subtests on each
backend. Go unit tests and `go vet ./...` passed.

Native INKEYS still missed the indexed HASH on Flex. This is the existing
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) behavior.
The CHAR mismatch came from the driver's direct lookup planner.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

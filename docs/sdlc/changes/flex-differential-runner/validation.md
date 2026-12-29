# Validation

2026-12-28 · Redis Software 8.8.0 on RAM and Flex, three shards per database,
with verified active 4× QPF, six Search workers, and 32 connections. The Flex
fixture used 4 GiB RAM and 16 GiB total capacity.

The baseline at `68d77849` matched 9 of 11 paired cases. Both mismatches used
the same application-owned index with 4,098 indexed documents, a 9 MiB HASH,
and a filter that excluded one additional HASH from the index.

| Same predicate on RAM and Flex | RAM baseline | Flex baseline | Both after the fix |
| --- | --- | --- | --- |
| `__key = ANY(ARRAY[…])`, with duplicates, an excluded key, and NULL | 9001, 9002 | ADBC `NOT_IMPLEMENTED` after INKEYS missed at the 4,095-document scan proof limit | 9001, 9002 once each |
| `(__key = '…:wide' AND n = 9001) OR (__key = '…:other' AND n > 9002)` | 9001 | Same INKEYS proof failure | 9001 |

The expanded corpus matched all 17 cases with zero infrastructure errors.
The additional live cases cover index creation, UTF-8 equality, ALTER TABLE,
UPDATE and DELETE counts, and readback. The full paired report also confirms
exact BIGINT values beyond 2^53, duplicate preservation, matching
`22P02` for an invalid cast, and both physical keys in CHAR equality.

The full native ADBC suite passed 584 tests and three subtests on each backend.
All 47 pgdiff unit tests passed, along with the Go unit suite and `go vet ./...`.

The focused Go tests passed on both backends at the 16,383-document proof
limit. For the 9 MiB HASH, native INKEYS reported one match on RAM and zero
on Flex. Both SQL predicates still returned the expected rows, and the
application filter excluded the unindexed HASH.

The remaining native INKEYS miss is tracked in
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).
These mismatches came from the driver's choice of access path when the existing
server miss occurred. Validation found no new server defect that needed a
separate Jira issue.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

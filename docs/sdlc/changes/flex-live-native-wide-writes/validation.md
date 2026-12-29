# Validation

2026-12-28 · Redis Software 8.8.0, three primary shards, verified 4× QPF.
The focused Flex fixtures had 256 MiB and 4 GiB RAM.

| Check | RAM before the fix | Flex before the fix | After the fix |
| --- | --- | --- | --- |
| Live INSERT with 25 MiB in one unindexed field | Affected one row and returned the full length | The driver refused the row at its 24 MiB function budget | RAM and both Flex fixtures returned the same row and length |
| Live UPDATE setting one field to 62 MiB | Returned the full length and retained the TTL and unmapped field | Redis on the 256 MiB fixture refused the Function arguments | RAM and both Flex fixtures returned the same length and retained the TTL and unmapped field |

The focused Go runs passed on RAM and both Flex fixtures. A concurrent
writer caused SQLSTATE 40001 for both watched INSERT and UPDATE on each
fixture. The concurrent value remained intact. The existing Flex live,
UTF-8 TAG, and Arrow boundary checks also passed. Flex still refuses an
oversized live SQL INSERT before writing any row in that statement.

The full native ADBC suite passed 584 tests and three subtests on RAM and
4 GiB Flex. The Go unit suite and `go vet ./...` passed. The focused wide
write and WATCH conflict tests passed under the race detector on 256 MiB
Flex.

The same single-key FCALL_RO with a 62 MiB argument succeeded on RAM and
4 GiB Flex and was refused on 256 MiB Flex. The native behavior is recorded
in [MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441).

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

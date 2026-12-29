# Validation

Compared merged #1240 (`3a2347619`) and the fix on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards and 4 GiB
RAM on Flex. The targeted Flex fixture used one shard with 256 MiB of
RAM within a 1 GiB database.

The four regressions use a 130-key IN list or ANY array against a
4,098-document application index, with one 9 MiB HASH in each request
batch and one source HASH excluded by the index FILTER. The baseline
returned both wide HASHes on RAM and failed the 4,095-document scan
proof on Flex. Both backends now return the ordered pair (9001, 9002)
and the aggregate (129, 0, 9002) for the respective statements.

A focused unit test verifies that 130 INKEYS and TYPE requests are
split into batches of 128 and two commands, share one complete proof,
and exclude a HASH that is absent from the index.

| Sweep | Merged #1240 | With the fix |
| --- | --- | --- |
| Broad RAM versus 4 GiB Flex | 724/728 | 728/728 |
| Unmanaged probes on RAM versus 256 MiB Flex | 42/46 | 46/46 |

There were four fixes and no regressions, changed RAM outcomes, or
infrastructure errors. The broad sweep includes 151 matching SQL-error
cases. Focused membership and CHAR tests passed on both backends. The
Go unit suite, `go vet ./...`, and all 49 pgdiff unit tests passed.

The direct INKEYS control over the same 4,098-document index returned
one match for each 9 MiB HASH on RAM and zero for each on 256 MiB Flex.
The FILTER-excluded HASH returned zero on both. The driver returned both
wide rows using the complete application-index proof. The native misses
are covered by [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).
No new server issue surfaced.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

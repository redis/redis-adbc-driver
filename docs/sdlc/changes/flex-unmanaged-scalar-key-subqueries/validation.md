# Validation

Compared with merged #1250 (`09dcffa0`) on Redis Software 8.8.0 with
verified active 4× QPF. The broad Flex fixture used three shards and
4 GiB of RAM. The 256 MiB fixture used one shard in a 1 GiB
database.

The 256 MiB baseline reproduced 20 differences across 24 ordered
read and aggregate probes. They use a filtered application index
with 4,099 documents, two indexed 9 MiB HASHes, and one
FILTER-excluded HASH.

The full 256 MiB comparison improved from **227/247** to **247/247**,
with no regressions, RAM result changes, or infrastructure errors.
The control probes preserved NULL behavior and evaluation order. Both
backends reported the scalar cardinality error when evaluated and
returned the expected row when the error was short-circuited.

The expanded broad sweep improved from **882/902** to **902/902**,
including 152 cases with matching SQL errors. It fixed all 20
differences with no regressions, RAM result changes, or infrastructure
errors.

Native INKEYS returned both indexed 9 MiB HASHes on RAM and missed both
on 256 MiB Flex. Match-all counted 4,099 documents on each backend and
the same FILTER-excluded HASH stayed outside the index. The complete
point-read membership proof remains bounded at 16,383 documents.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)

Go unit tests, Go vet, 49 pgdiff unit tests, and focused Redis Software
Go tests on both backends passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

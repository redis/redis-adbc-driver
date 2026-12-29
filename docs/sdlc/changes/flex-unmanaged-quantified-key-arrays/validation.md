# Validation

Compared with merged #1247 (`5e4b3d5f`) on Redis Software 8.8.0 with
verified active 4× QPF. The broad Flex fixture used three shards and
4 GiB of RAM. The low-memory fixture used one shard with 256 MiB
of RAM in a 1 GiB database.

The probe matrix runs ordered reads and aggregates across eight
quantified predicates on a filtered, 4,099-document application index
with two indexed 9 MiB HASHes and one FILTER-excluded HASH.
The standalone baseline matrix reproduced 16 differences on 256 MiB
Flex. The original broad corpus passed all 804 cases.

The complete 256 MiB corpus improved from **154/170** to **170/170**.
All 16 differences were fixed with no regressions, RAM result changes,
or infrastructure errors. On both backends, each sequence probe
confirmed the surrounding expression ran exactly once, and the
empty-array probe returned the fixture row.

The expanded broad sweep improved from **809/825** to **825/825**,
including 151 cases with matching SQL errors. It fixed all 16
differences with no regressions, RAM result changes, or infrastructure
errors.

Native INKEYS returned both indexed 9 MiB HASHes on RAM and missed both
on 256 MiB Flex. Match-all counted 4,099 documents on each backend and
the application FILTER excluded the same HASH. The complete point-read
membership proof remains bounded at 16,383 documents.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)

Go unit tests, Go vet, 49 pgdiff unit tests, and focused Redis Software
Go tests on both backends passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

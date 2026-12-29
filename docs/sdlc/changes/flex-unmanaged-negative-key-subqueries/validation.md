# Validation

Compared with merged #1249 (`15e96a7c`) on Redis Software 8.8.0 with
verified active 4× QPF. The broad Flex fixture used three shards and
4 GiB of RAM. The 256 MiB Flex fixture used one shard in a 1 GiB
database.

The baseline matrix reproduced 20 differences on 256 MiB Flex.
It ran ordered reads and aggregates across ten subquery shapes
against a filtered 4,099-document application index with two
indexed 9 MiB HASHes and one FILTER-excluded HASH.

The full 256 MiB corpus improved from **198/218** to **218/218**,
with no regressions, RAM result changes, or infrastructure errors.
The control probes preserved NULL and empty-input behavior, evaluation
order, and short-circuiting of a volatile subquery on both backends.

The expanded broad sweep improved from **853/873** to **873/873**,
including 151 cases with matching SQL errors. It fixed all 20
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

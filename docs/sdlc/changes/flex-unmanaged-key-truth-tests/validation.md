# Validation

Compared with merged #1248 (`3682141d`) on Redis Software 8.8.0 with
verified active 4× QPF. The broad Flex fixture used three shards and
4 GiB of RAM. The 256 MiB Flex fixture used one shard in a 1 GiB
database.

The baseline probe matrix reproduced 20 differences on 256 MiB Flex.
It ran ordered reads and aggregates across ten Boolean predicate
shapes on a filtered, 4,099-document application index, with two
indexed 9 MiB HASHes and one FILTER-excluded HASH.

The complete 256 MiB corpus improved from **174/194** to **194/194**.
All 20 differences were fixed, with no regressions, RAM result changes,
or infrastructure errors. The sequence probes confirmed that earlier
and later conjuncts still ran when required. The tests that accept
unknown returned the expected fixture row on both backends.

The expanded broad sweep improved from **829/849** to **849/849**,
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

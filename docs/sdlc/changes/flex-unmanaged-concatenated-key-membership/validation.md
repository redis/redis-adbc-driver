# Validation

Compared with merged #1253 (`e972ee53`) on Redis Software 8.8.0 with
verified active 4× QPF. The broad Flex fixture used three shards and
4 GiB of RAM. The 256 MiB Flex fixture used one shard in a 1 GiB
database.

The baseline reproduced 32 differences across 16 concatenated-key
predicates, each tested as an ordered read and as an aggregate. The
application index contained 4,099 documents after filtering, including
two indexed 9 MiB HASHes. The same filter excluded one HASH.

The 256 MiB corpus improved from **309/341** to **341/341**. It fixed
all 32 differences with no regressions, RAM result changes, or
infrastructure errors. The four sequence probes matched across RAM
and Flex for NULL behavior, evaluation order, and short-circuiting.

The expanded broad sweep improved from **964/996** to **996/996**,
including 153 cases with matching SQL errors. It fixed all 32
differences with no regressions, RAM result changes, or infrastructure
errors.

Native INKEYS returned both indexed 9 MiB HASHes on RAM and missed both
on 256 MiB Flex. Match-all counted 4,099 documents on each backend and
both indexes excluded the same HASH. The complete point-read proof
remains bounded at 16,383 documents.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)

Go unit tests, Go vet, 49 pgdiff unit tests, and focused Redis Software
Go tests on both backends passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

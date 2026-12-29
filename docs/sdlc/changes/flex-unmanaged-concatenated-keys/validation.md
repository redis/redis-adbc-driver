# Validation

Compared with merged #1252 (`3ae0bae3`) on Redis Software 8.8.0 with
verified active 4× QPF. The broad Flex fixture used three shards and
4 GiB of RAM. The 256 MiB Flex fixture used one shard in a 1 GiB
database.

The baseline reproduced 24 differences across 12 concatenated-key
predicates, each run as an ordered read and as an aggregate. The index
contained 4,099 documents after filtering, including two 9 MiB HASHes.
The filter excluded one HASH.

The complete 256 MiB comparison improved from **281/305** to
**305/305**, with no regressions, RAM result changes, or
infrastructure errors. Both backends preserved earlier expressions,
evaluated later expressions after NULL, and skipped later or volatile
expressions when the predicate short-circuited.

The expanded broad sweep improved from **936/960** to **960/960**,
including 153 cases with matching SQL errors. It fixed all 24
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

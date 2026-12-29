# Validation

Compared with merged #1251 (`a23f4bda`) on Redis Software 8.8.0 with
verified active 4× QPF. The broad Flex fixture used three shards and
4 GiB of RAM. The 256 MiB fixture used one shard in a 1 GiB
database.

The baseline reproduced 24 differences across 12 scalar-bound
range shapes, each run as an ordered read and as an aggregate. The
application index contained 4,099 documents after filtering, including
two 9 MiB HASHes. The filter excluded one HASH.

The expanded 256 MiB comparison improved from **253/277** to
**277/277**. Both backends preserved earlier and later expression
evaluation, short-circuited the unused volatile or invalid scalar
bound, and evaluated both row tails for the matching key.
There were no regressions, RAM result changes, or infrastructure
errors.

The expanded broad sweep improved from **908/932** to **932/932**,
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

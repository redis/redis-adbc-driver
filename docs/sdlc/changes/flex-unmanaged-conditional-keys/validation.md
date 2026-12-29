# Validation

Compared the fix with merged #1246 (`022a9baec`) on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards and 4 GiB
of RAM on Flex. The targeted Flex fixture used one shard with 256 MiB
of RAM in a 1 GiB database.

The original broad corpus passed all 784 cases at baseline. The new
standalone 256 MiB matrix reproduced 16 differences with no
infrastructure errors. It ran ordered reads and aggregates over eight
conditional predicate shapes against a filtered, 4,099-document
application index with two 9 MiB HASHes and a FILTER-excluded HASH.

The full 256 MiB parity corpus improved from **133/149** to **149/149**,
with no regressions, RAM result changes, or infrastructure errors.
Four sequence probes confirmed that CASE honors first-match ordering,
NULL leaves later conjuncts eligible to run, a preceding conjunct still
runs, and COALESCE evaluates the selected CASE branch once.

The expanded broad sweep improved from **788/804** to **804/804**,
including 151 cases with matching SQL errors. It fixed all 16
differences with no regressions, RAM result changes, or infrastructure
errors.

Native INKEYS returned both indexed 9 MiB HASHes on RAM and missed both
on 256 MiB Flex. Match-all counted 4,099 documents on each backend, and
the application FILTER excluded the same HASH. The complete point-read
membership proof remains bounded at 16,383 documents.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)

Go unit tests, Go vet, 49 pgdiff unit tests, and focused Redis Software
Go tests on both backends passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

# Validation

Compared merged #1244 (`cd9602861`) and the fix on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards and
4 GiB RAM on Flex. Targeted Flex used one shard with 256 MiB RAM in
a 1 GiB database.

Five literal row predicates run as ordered reads and aggregates against
the same 4,099-document filtered index. The repros cover a literal row
IN list, a longer list that uses SQL's hash membership evaluator,
null-safe row equality, leading row guards under OR, and mirrored
row equality. The baseline returned rows on RAM and hit Flex's
4,095-document source-scan proof limit. The complete SQL predicate
still excludes the indexed HASH with a mismatched tuple value, and the
application FILTER excludes the other HASH.

The broad sweep improved from **760/770** to **770/770**, including
151 matching SQL-error cases. The 256 MiB unmanaged sweep improved from
**78/88** to **88/88**. There were ten fixes and no regressions, changed
RAM outcomes, or infrastructure errors.

A false leading key check skipped the later sequence expression on
both backends. A NULL leading key comparison still evaluated it.
Focused membership, CHAR, and planner tests passed on both backends.
Go unit tests, `go vet ./...`, and all 49 pgdiff unit tests passed.

The direct INKEYS control against the same 4,099-document index
returned one match for each 9 MiB HASH on RAM and zero for each on
256 MiB Flex. The FILTER-excluded HASH returned zero on both.
The native misses are tracked in [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).
No new server issue surfaced.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

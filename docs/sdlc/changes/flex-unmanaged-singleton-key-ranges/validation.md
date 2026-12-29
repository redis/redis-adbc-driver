# Validation

Compared merged #1242 (`fb5f28af6`) and the fix on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards and 4 GiB
RAM on Flex. The targeted Flex fixture used one shard with 256 MiB of RAM
within a 1 GiB database.

The five predicate shapes ran as ordered reads and aggregates against a
4,098-document application index with two 9 MiB HASHes and a separate
FILTER-excluded HASH. The baseline returned the expected rows on RAM
and hit the 4,095-document scan proof limit on Flex. With the fix,
BETWEEN, mirrored bounds, BETWEEN SYMMETRIC, and a nested guard return
one row with value 9001. The union of two singleton ranges returns 9001
and 9002. Both backends return matching aggregates and exclude the
FILTERed key.

The broad sweep improved from **739/749** to **749/749**, including
151 matching SQL-error cases. The 256 MiB unmanaged sweep improved from
**57/67** to **67/67**. Neither sweep found regressions, changed RAM
outcomes, or infrastructure errors. The new sequence probe confirmed
short-circuit behavior on both backends.

Go unit tests, `go vet ./...`, all 49 pgdiff unit tests, and focused
membership, CHAR, and range-planner tests passed.

Native INKEYS returned one for each 9 MiB HASH on RAM and zero for each
on 256 MiB Flex, with 4,098 documents in each complete index. The
FILTER-excluded HASH returned zero on both. The misses are tracked in
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).
No new server issue surfaced.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

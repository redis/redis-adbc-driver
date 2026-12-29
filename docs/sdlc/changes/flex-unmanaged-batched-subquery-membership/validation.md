# Validation

Compared merged #1241 (`7201df99f`) and the fix on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards and
4 GiB RAM on Flex. Targeted Flex used a single shard with 256 MiB of
RAM in a 1 GiB database.

The four subquery forms each run an ordered read and an aggregate on
the same 4,098-document application index. The fixture uses two 9 MiB
HASHes, one FILTER-excluded key, duplicate requested keys, a NULL,
and an out-of-scope key. The baseline hit the 4,095-document source
scan proof limit on Flex. RAM and fixed Flex both return the ordered
pair (9001, 9002) and the aggregate (129, 0, 9002).

The broad sweep improved from **730/738** to **738/738** and the
256 MiB unmanaged sweep improved from **48/56** to **56/56**. There
were eight fixes and no regressions, changed RAM outcomes, or
infrastructure errors. The broad sweep includes 151 matching SQL
error cases. The sequence probes matched, including calculated
LIMIT and OFFSET. Go unit tests, `go vet ./...`, all 49 pgdiff unit
tests, and focused membership and CHAR tests on both backends passed.

The direct native INKEYS control on the same 4,098-document index
returned one for each 9 MiB HASH on RAM and zero for each on
256 MiB Flex. Both returned zero for the FILTER-excluded HASH.
The driver returned both wide rows using the complete application
index proof. [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)
tracks the native misses. No new server issue surfaced.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

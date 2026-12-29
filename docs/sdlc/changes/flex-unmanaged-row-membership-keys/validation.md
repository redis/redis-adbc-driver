# Validation

Compared merged #1243 (`8f2c68684`) and the fix on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards and 4 GiB
RAM on Flex. The targeted Flex fixture used one shard with 256 MiB of
RAM in a 1 GiB database.

Four tuple predicates run as ordered reads and aggregates against the
same 4,099-document filtered application index. The fixture includes
two 9 MiB HASHes, an indexed HASH with a mismatched tuple value, and
a FILTER-excluded HASH. The baseline returned rows on RAM and hit the
4,095-document scan proof limit on Flex. The repros cover cached row
IN, reversed tuple ordinals with equality ANY, VALUES under OR, and
a guarded row IN.

The broad sweep improved from **750/758** to **758/758**, including
151 matching SQL-error cases. The 256 MiB unmanaged sweep improved
from **68/76** to **76/76**. There were eight fixes and no regressions,
changed RAM outcomes, or infrastructure errors.
Both backends return the two wide rows (9001 and 9002), while rejecting
the indexed HASH with the mismatched tuple value and the HASH excluded
by the index FILTER. The row-membership short-circuit probe left the
sequence at the same value on RAM and Flex. Go unit tests, `go vet
./...`, all 49 pgdiff unit tests, and focused membership and CHAR tests
on both backends passed.

The direct native INKEYS control against the same 4,099-document
application index returned one match per 9 MiB HASH on RAM and zero
for each on 256 MiB Flex. Both returned zero for the FILTER-excluded
HASH. The native misses are tracked in
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916). No new
server issue surfaced.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

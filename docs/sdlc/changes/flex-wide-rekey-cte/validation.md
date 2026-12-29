# Validation

Compared merged #1238 (`c4cada3d9`) and the fix on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards on each
backend, with 4 GiB of RAM on Flex v2. The targeted Flex fixture used one
shard with 256 MiB of RAM in a 1 GiB database.

| Same SQL on RAM and Flex | Flex baseline | RAM baseline and both with the fix |
| --- | --- | --- |
| Physical rename of a table with an indexed lookup and 62 MiB payload | 24 MiB function budget refusal | Rename succeeds, the new index resolves the row, and the BIGINT, payload and NULL values match |
| Physical rename to an occupied table, then retry with a free name | 24 MiB function budget refusal | Duplicate-table SQLSTATE `42P07`, both existing tables intact, then successful retry |
| INSERT in a data-modifying CTE | 24 MiB function budget refusal | CTE result and published 25 MiB value match |
| UPDATE in a data-modifying CTE | 24 MiB function budget refusal | CTE result, published 25 MiB value and cleared field match |
| MERGE in a data-modifying CTE | 24 MiB function budget refusal | CTE result, published 25 MiB value and cleared field match |
| Outer query error after a wide CTE INSERT | 24 MiB function budget refusal | Division-by-zero SQLSTATE `22012` and no published row |

- The broad pgdiff sweep improved from **712/718** to **718/718**, including
  151 matching SQL-error cases. The targeted 256 MiB probes improved from
  **10/16** to **16/16**, including three matching SQL-error cases.
- Neither completed sweep reported regressions, changed RAM results, or
  infrastructure errors.
- Focused Go tests passed on RAM and 256 MiB Flex. They verified new
  physical row and index identities, pinned-generation readability, an
  unchanged catalog root after a conflicting rename, and scratch cleanup.
  CTE and materialized-view rollback, writer fences, and the utility packet
  boundary also passed.
- Go unit tests, `go vet ./...`, and all 49 pgdiff unit tests passed.

The same native 62 MiB argument passed on RAM and returned
`keys and arguments would exceed Lua memory limit` on 256 MiB Flex.
The driver stages the row bytes with HSET and uses a small function call
to publish the image. [MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441)
tracks the existing native limit. No new server-side defect surfaced.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

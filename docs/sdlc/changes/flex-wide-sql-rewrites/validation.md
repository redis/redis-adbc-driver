# Validation

Compared merged #1237 (`285f2e1f`) and the fix on Redis Software 8.8.0 with
verified active 4× QPF. The broad sweep used three shards on RAM and Flex v2
with 4 GiB of RAM. The targeted Flex fixture used one shard and 256 MiB of
RAM within a 1 GiB database.

| SQL on the same data | Flex baseline | RAM baseline and both with the fix |
| --- | --- | --- |
| `CREATE TABLE AS` | 24 MiB argument budget refusal | One row with a 25 MiB binary value |
| `ALTER TABLE ... ALTER COLUMN ... TYPE ... USING` | 24 MiB argument budget refusal | Two rows with converted IDs and preserved payloads and nullability |
| `CREATE INDEX` on a previously unindexed column | 24 MiB argument budget refusal | An equality lookup returns the correct row and 25 MiB payload length |
| `CREATE MATERIALIZED VIEW` | 24 MiB argument budget refusal | The new view returns a 25 MiB binary value |
| `REFRESH MATERIALIZED VIEW` | 24 MiB argument budget refusal | The newly published view replaces the 3-byte value with the 25 MiB value |

- Broad pgdiff sweep with the expanded corpus went from **707/712** to
  **712/712**, including 148 cases that returned the same SQL error.
- Wide SQL probes on 256 MiB Flex went from **5/10** to **10/10**.
- Neither sweep reported changed RAM outcomes, regressions, or
  infrastructure errors.
- Focused Go integration covered preservation of the previously published
  materialized view after a later row exceeded 64 MiB, cleanup of staged
  HASHes, writer fences, DML rollback, the utility packet boundary, and
  ordinary managed DDL.
- Go unit tests, `go vet ./...`, and 49 pgdiff unit tests passed.

A native read-only Redis Function received a 62 MiB argument on RAM.
The same call on 256 MiB Flex returned `keys and arguments would exceed
Lua memory limit` ([MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441)).
The driver sends the row bytes with HSET and publishes the staged image
with a bounded Redis Function. The sweeps found no new server-side defect.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).

# Intent

2026-12-08. Requested by the Claude Code session that made
[#900](https://github.com/redis/redis-adbc-driver/pull/900) (RAM TAG key mirrors,
[#677](https://github.com/redis/redis-adbc-driver/issues/677)), as a follow-up
found while measuring it. See [spec](spec.md), [plan](plan.md) and
[validation](validation.md).

## Problem

A pushed index union holds at most `maxUnionTerms` (1,000) values. A longer
literal `IN` list is read whole, each row probing the list's hash set
(`go/inlist.go`), and so are longer row `IN` lists and `IN` subqueries. While
measuring #900 on Redis Software RAM (3 shards, 4x QPF), `SELECT id, amount
FROM orders WHERE id IN (<4,000 ids>)` on a 1,000,000-row table took about 6 s
as a full scan. Raw Search answered a 4,000-key union on the `id` column's TAG
key mirror (`__adbc_ktag_id`) in 8–11 ms, against 135 ms for the same keys as
NUMERIC points.

The 1,000-value limit was set for NUMERIC point unions, which cost about 45 µs
per term on RAM. A TAG mirror term costs about 2 µs.

Measuring the prototype found two more costs that grow with the list:

- Binding a statement checked its WHERE clause for Map/Union values
  (`checkRecords`) by walking each operator's operands again, quadratic in
  the OR chain a literal `IN` list becomes: about 4 s for 10,000 values and
  16 s for 20,000, in every build, before any Redis command.
- Reads that split a table into 65,536-row partitions (parallel aggregates
  and top-k) and reads in row-ID windows evaluate the whole union again in
  each partition or window, so their cost grows with the square of the list.

## Desired outcome

On RAM, a long `IN` list over an integer column with a published TAG key
mirror (`keyTagIndexed`) is pushed down as one union on the mirror, up to a
larger limit taken from measurement, when that is cheaper than the scan it
replaces, including in the partitioned reads, and never when a complete
candidate read could not take its candidates. Binding a long list costs time
linear in its length. Results, NULL semantics, exact values and residual
rechecks stay the same.

## Exclusions

- NUMERIC point unions and columns without a mirror keep `maxUnionTerms`.
- Flex keeps `maxUnionTerms` for these unions: only RAM was measured here
  (transactional workloads run on RAM, analytical ones on Flex). Flex's fact
  key demands have their own limits (`flexDemandTerms`, `flexKeyTagTermsMax`).
- Streamed join key demands, semi-join probes and native join lookups keep
  their own limits; they are planner choices with their own measurements.
- No storage or index layout change: #900's mirrors are used as they are.
- Analytical workloads were not measured.

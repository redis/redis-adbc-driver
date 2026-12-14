# Intent

2026-12-02; base main `7c399af9`. Requested by the project owner: "when driver
is connected to a flex cluster (it auto senses), make those benchmarks run"
(TPC-DS, TPC-H and SSB), and, asked whether the driver should auto-detect Flex
at connect with a temporary-index probe: "Yes, auto-detect". See
[spec](spec.md), [plan](plan.md), [validation](validation.md). Tracking: #778.

## Problem

- **Flex mode is opt-in.** The driver selects its Flex stopgap (plain indexes,
  exact directories, client-side evaluation) only with `adbc.redis.flex=true`.
- **Without the option, a Flex database fails late.** Redis Software 8.2.6
  passes the legacy default-mode guard (#314). So the connection succeeds in
  default mode, and the first CREATE TABLE fails with `SEARCH_QUERY_BAD Disk
  index does not support SORTABLE fields`. Tables created in Flex mode refuse
  to open without the option (`plain-index tables require
  adbc.redis.flex=true`).
- **Every Flex client has to configure it.** That includes benchmark profiles,
  the DuckDB extension and BI tools. Benchmarks run on Flex only through an
  explicit profile option.

## Why a probe

Through the database endpoint, a Flex database answers read-only commands
exactly as a RAM database does. On 2026-12-02, on the two test databases of
one Redis Software 8.2.6-58 cluster:
- `FT.AGGREGATE`, with or without `WITHCURSOR`, `FT.SEARCH … SORTBY` and
  `FT.INFO` on a missing index replied `Index not found` on both.
- `INFO` showed no Flex, flash or bigstore field, `CONFIG GET` returned nothing
  for them, and `FT.CONFIG` is an unknown command.

Only the management API tells them apart, and clients don't have it. It has
two separate properties:
- `bigstore_version` 2 is Flex v2: keys and values tiered to flash.
- `search_on_bigstore`, which defaults to false, runs Search with disk indexes
  (Search on Flex). A Flex v2 database without it keeps Search's indexes in
  RAM.

The second is the property that matters here. The driver's Flex mode exists
because Search's disk indexes refuse SORTABLE and NOINDEX fields and aggregate
cursors, not because of where the HASHes live. A read-only signal for both was
requested upstream. Until one exists, the only client-visible difference is that
Search on Flex refuses a SORTABLE field when an index is created. So the probe
detects Search on Flex, not Flex v2 itself. A Flex v2 database with RAM indexes
accepts the field and keeps default mode; that case isn't tested here.

## Desired behavior

- With the option unset, the driver detects Flex when it connects and uses its
  Flex mode, exactly as `adbc.redis.flex=true` would. On RAM databases it uses
  default mode, as now.
- Explicit `true` and `false` keep their current meaning.

## Exclusions

- No change to what Flex mode supports or how it executes. Its refusals (ALTER
  TABLE, live tables, managed foreign imports and others) stay.
- Query speed on Flex is separate work (#636, #658 and the TPC-DS timeout
  issues).
- Benchmark runs. Later the same day the project owner said: "we don't need
  tpc-h, ssb and tpc-ds benchmarks now". Benchmark harnesses and profiles are
  unchanged and still set the option explicitly.
- Reader-only retained-result connections don't probe; they never initialize
  Search capabilities.

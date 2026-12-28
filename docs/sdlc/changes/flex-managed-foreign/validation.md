# Managed foreign indexes on Flex — validation

2026-12-28 · Baseline `ecfcd48b`

The baseline rejected managed foreign indexes with `0A000`. Tests used
disposable three-shard Redis Software RAM and Flex v2 databases with TLS/RESP3.
The Flex fixture used Software 8.2.6-58, Redis 8.8.0 and Search 8.8.8 with
Search on disk. Management checks confirmed active 4× QPF, six Search workers,
`mnp` routing, 32 connections and noeviction. RAM setup used
`make -C go redis-up` and its 4× QPF verification.

The full native ADBC suite passed 584 tests and three subtests on each of
RAM and Flex, with zero failures or setup errors.

## Focused Go results

- Flex discovery passed for open, reference and existing modes, connection
  option changes, indexes dropped during discovery, and conflicting ownership
  modes. A 100,001-row managed import passed, including exact row counts and
  unchanged source data. Capture passed with overlapping prefixes, filters and
  a source key containing an invalid UTF-8 byte.
- Flex rejected an ambiguous large-HASH membership miss without publishing
  the refresh. The prior copy and the application HASH stayed available.
- A restricted Flex connection read the already-published copy without
  gaining write access. Native Go refresh passed cancellation and deadline
  sweeps on both modes, and foreign-copy partitions preserved row ownership
  and exact source keys. The focused RAM discovery, permission, capture and
  native-index policy checks also passed.
- The targeted Flex allowlist check had three passes and the one expected
  upstream `TestSQLTagLongValues` failure (MOD-22185). The standalone
  snapshot selection skipped the RAM-only concurrent probe race and late
  projection cases.

Unit-only `go test -count=1 -p 1 ./...`, `go vet ./...`, and
`git diff --check` passed.

See the [intent](intent.md), [specification](spec.md) and [plan](plan.md).

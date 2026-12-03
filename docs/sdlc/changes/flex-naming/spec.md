# Spec

2026-12-03; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

- The Flex guide is `docs/redis-flex.md` (was `docs/redis-flex-stopgap.md`),
  titled "Redis Flex". Its opening says the driver supports Redis Flex v2
  with Search on disk through Flex mode and links its restrictions.
- `CLAUDE.md`, `AGENTS.md`, `README.md` and the current guides (driver
  reference, feature matrix, snapshots, statistics, partition coverage,
  unmanaged tables and partitions, the Flex compatibility report's pointers)
  say "Flex mode" instead of "stopgap" or "experimental Flex mode". The
  feature matrix status is "Restricted" instead of "Experimental".
- The unmanaged-tables section is "Redis Software Flex"
  (`#redis-software-flex`).
- Flex refusals read `Flex mode does not support <operation>` (ADBC
  NotImplemented, as before).
- `TestFlexStopgap` is `TestFlexMode` in `go/flex_mode_test.go`; its table is
  `it_flex_mode`.
- ClickBench's `--storage` choices are `ram` and `flex` (was `flex-stopgap`);
  `flex` still sets `adbc.redis.flex=true`. Results recorded with
  `flex-stopgap` aren't resumable under the new name.
- The guide's historical sections keep their evidence, renamed "pre-snapshot
  implementation"; their ratios are labeled as the pre-snapshot Flex mode's.

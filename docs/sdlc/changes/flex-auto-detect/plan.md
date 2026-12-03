# Plan

2026-12-02; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Code

- `go/flex.go`: `detectSearchOnFlex` sends the SORTABLE probe once and
  classifies the reply (`flexDetected`, `flexNotDetected`, `flexUndecided`, or
  an error for an unknown outcome). It drops the index after `OK` and after
  an unknown outcome. `configureSearch(false)` no longer sends the legacy
  `FT.AGGREGATE` guard.
- `go/database.go`:
  - `adbc.redis.flex` takes `auto` (stored as ""), `true` or `false`.
  - `flexMode` reports a decided mode (explicit or remembered); `resolveFlex`
    probes when it isn't decided and remembers a definitive result in
    `flexMemo`, under its mutex.
  - `openConnection` checks the Flex refusals (live tables, managed foreign
    indexes) before dialing when the mode is decided, and again after
    detection. It applies the Flex worker defaults for the resolved mode and
    passes that mode to `configureSearch` and the connection.
  - `connectionQueryWorkers` and `applyFlexWorkers` take the resolved mode.
  - `refuseFlex` and its probe index name are removed.
- `go/connection.go`: the connection keeps its resolved mode and returns it
  for `GetOption(adbc.redis.flex)`.
- `go/hashscan.go`: `dialHashesWithPin` resolves the mode for its store, so
  adoption, copy, check, live registration and operation control see it.
  `live.go` and `live_evolve.go` refuse Flex by the store's mode.
- `go/hashcheck.go`: `server.flex` reports the resolved mode. The checklists'
  legacy Flex blocker is removed, so copies and managed-copy imports behave
  in Flex mode as they did with `true`.

## Tests

- `flex_detect_test.go` (no server): option values, every reply class
  (including wrapped, joined and plain-text refusals and failed cleanups), the
  exact probe and cleanup commands, that both are sent without retries,
  per-handle caching, and worker defaults after detection.
- `flex_detect_integration_test.go`:
  - on the Flex test database, without the option: Flex mode, SQL DDL, DML
    and reads, a second connection, live registration refused, the HASH check
    report (Flex, with no Flex blocker), a HASH copy, a managed-copy import,
    explicit `false` failing on SORTABLE, and no probe index left behind;
  - on the RAM test database: default mode, SQL, no probe index left.
- The snapshot harness and `TestFlexQueryWorkerDefaults` use the resolved mode.

## Docs

- `docs/redis-flex-stopgap.md`, `docs/driver-reference.md`,
  `docs/unmanaged-tables.md`, `docs/redis-flex-compatibility.md`, the
  README and CLAUDE.md: Flex mode is detected by default; `true` and `false`
  force a mode; older Flex builds are unsupported.
- `docs/redis-flex-stopgap.md` and `docs/driver-reference.md` no longer say
  Flex mode refuses managed-copy HASH imports or that copying needs a
  non-Flex database: neither was true on 8.2.6 with `true`.
- Benchmark harnesses (`benchmarks/clickbench`, `benchmarks/olap-release`)
  keep setting `adbc.redis.flex` explicitly, which still works. Their sources
  and historical results are unchanged.

## Verification

Unit pass; the new tests on the Flex and RAM test databases; the full package
on both test databases. Record the results in [validation](validation.md).
Benchmark runs aren't part of this change.

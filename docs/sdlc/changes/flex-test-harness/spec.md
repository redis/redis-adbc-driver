# Specification

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Contract

Test code only. In default mode (RAM), every assertion and fixture behaves as
before, apart from the robustness test, which runs only on Flex. In Flex mode:

- **Inspection.** `rawClient` connects to the database the harness's driver
  connection uses. It takes the first of `REDIS_ADMIN_URI`, `REDIS_URI`,
  `REDIS_SNAPSHOT_URI` and `REDIS_FLEX_URI` whose address and logical database
  match that connection, so the RAM suite keeps its administrative user. Stores
  built for inspection take the connection's mode.
- **Refused features.** `skipFlexRefusal` requires the refusal to be an ADBC
  `NotImplemented` error containing `experimental Flex mode does not support
  <operation>`, then skips with that message. Any other outcome fails,
  including success. `execOrSkipFlex` and `skipFlexStatement` apply it to a SQL
  statement. In default mode they run nothing extra.
- **Plans Flex mode doesn't use.** Where a test's subject is such a plan,
  `skipFlexPlan` skips at the point where the test finds that the plan wasn't
  selected, just before it would fail. If Flex mode ever selects the plan, the
  test's full assertions run there. Where the plan is only one assertion
  among others, that assertion is gated and the rest run on Flex.
- **Flex plans asserted instead,** where they are defined:
  - no `FT.AGGREGATE` (sort-capacity probe, capped query or reducer) for
    driver-side sorts and aggregates;
  - no segment counts when balancing partitions (equal spans);
  - the `Unauthorized` refusal, with nothing replayed, when a typed
    permission refusal meets publication;
  - plain-index descriptors for Flex tables;
  - the SCAN and INKEYS reader for unmanaged tables, which drops a mutated,
    deleted or retyped HASH and reserves no fetch workers;
  - an exact in-memory unmanaged `COUNT(DISTINCT)` with no spill directory;
  - four `FT.INFO` calls per unmanaged point read: one for the fresh pin, and
    the reader's checks before and after its page and at the end.
- **Fixtures.** The unmanaged aggregate test recreates its application index
  instead of `FT.ALTER`. The client row-filter comparison, which needs a
  Search aggregate cursor, skips with its reason. The robustness test's read
  deadline is 500 ms with a 1 s fault (was 50 ms and 200 ms), because the
  deadline applies to every read in the subtest. Its retry runs at the
  ordinary timeout and fails its own subtest, not the parent. Each subtest
  drops the idle execution pool after installing its fault dialer, because a
  pool with matching timeouts is reused with the dialer it was made with.

## Boundaries

- No driver file changes.
- Correctness assertions (results, NULLs, exact values, binary keys, Arrow
  ownership, cancellation) run in both modes wherever the fixture can run.
- A skip never replaces an assertion on RAM. Gating uses the connection's
  reported mode (`GetOption(adbc.redis.flex)`), not the environment.

## Acceptance

- Flex: the full suite fails only #784's and #785's tests; every skip is one
  of the listed kinds.
- RAM: the full suite passes as before.
- `gofmt -l` is empty and `go vet ./...` is clean.

## Risks

- A gated plan assertion could hide a future Flex plan regression. The Flex
  plans asserted above narrow this. Gated candidate and reducer coverage is
  RAM-only; Flex's own candidate paths (#739, #742) have their own tests.
- Exact Flex counts (four `FT.INFO` calls) must change if that reader changes.

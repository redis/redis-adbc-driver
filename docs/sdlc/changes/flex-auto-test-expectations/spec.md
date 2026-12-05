# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Contract

Only test code changes. Nothing changes in driver code, SQL, options, storage
or the Redis Functions inventory. In default mode, every assertion in the
changed tests is unchanged.

## Flex semi-join expectation

`flexSemiWholeBuilds(runs, semiJoins, bodies)` in `go/flex_harness_test.go`
states Flex mode's semi-join plan (#639, `semiJoinState`): each decorrelated
body is built whole once, with no per-row runs. `semiJoins` counts each body
read and each page-probe batch, so `semiJoins == bodies` also rules out
multi-batch probing. A Flex keyed build (#636) would also count one read per
body. It needs at least `flexKeyedMinInnerRows` (8,192) inner rows, more than
any of these fixtures has.

Each test takes its mode from its harness connection (`h.isFlex()`). In Flex
mode it asserts this plan where it used to assert a default-mode plan, and
then goes on:

| Test | Default mode (unchanged) | Flex mode |
|---|---|---|
| `TestSQLSemiJoinWholeBuildByCost` | page probes below the threshold, one cost build above it | for both cases, no cost build, one whole build, no per-row runs |
| `TestSQLSemiJoinJoinedBodies`, adaptive build | some per-row runs, then one build | one whole build, no per-row runs |
| `TestSQLSemiJoinParallelProbes` | at least 3 probe batches; parallel pages only with the 4-worker budget | 2 builds for the joined query and 1 for the scanned query; no per-row runs; no parallel probe pages. The division-by-zero fallback and the 1,999-row check still run. |
| `TestSQLSemiJoinResiduals`, scanned and joined outer | at least 3 probe batches | two whole builds, no per-row runs |
| `TestSQLSemiJoins`, 2,500 outer keys | at least 3 probe batches | one whole build, no per-row runs (as `TestSQLFlexSemiJoinBuildsInnerOnce`) |

Every query result is still checked against its expected rows, or against the
per-row oracle in the tests that have one.

## Plans on the connection's mode

`visitTestPlan(t, h, sql, hooks...)` no longer takes a `flex` argument. The
store it builds takes `h.isFlex()`, as its comment already said. So do
`testVisitSelectRows` and `testSemiJoinSharedScan`, which only passed their
argument on. On RAM the `default` subtests stay in default mode. On a Flex
database they run in Flex mode on their smaller fixtures. The `flex` subtests,
`TestSQLFlexKeyedSemiJoins` and `TestFlexParallelWholeRead` (#826, merged
after this branch started) already force `adbc.redis.flex=true`, so dropping
their `true` argument changes nothing.

## ACL Flex detection

`aclHarness.searchOnFlex` reports whether the database is Flex with Search on
disk. On Software it reads `bigstore` and `search_on_bigstore` for the
fixture's database from the management API (`softwareACLs.searchOnFlex`). On
Redis Open Source, where the harness uses ACL SETUSER, it is false.
`TestACLFlexDetection` expects connection flex `true` from the documented
driver user exactly when that is true, and `false` otherwise. The other two
users must still stay in default mode, undecided. The checks that nothing is
denied and no probe index is left behind are unchanged.

When `REDIS_SOFTWARE_API` or `REDIS_SOFTWARE_CONTAINER` is missing on
Software, or the cluster has more than one database, the ACL harness still
fails. That stays as the [ACL harness spec](../software-acl-rest-harness/spec.md)
requires. A shared cluster that holds several test databases can't run these
tests.

## Risks

- An expectation derived from `h.isFlex()` follows detection. Detection itself
  is tested elsewhere: `TestFlexAutoDetectOnFlex` and `TestFlexAutoDetectOnRAM`,
  and here `TestACLFlexDetection`, whose oracle is the management API.
- If the Flex semi-join rule changes, for example to probe again, these Flex
  expectations fail and must be revisited along with it.

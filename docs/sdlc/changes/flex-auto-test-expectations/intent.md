# Intent

2026-12-04; investigated on `main` `dda40c89`, then based on `main` `46d50b0f`
(#825 merged). Requested in a Claude Code session that
was validating PR #825 (TPC-H Q9 on Redis Software Flex). It ran
`go test -run 'Flex|Star|Snowflake|Join|Semi'` with `REDIS_URI` set to a small
Flex test database, and nine tests failed. They failed with the same messages
on `main` `17573a06`, so the failures predate #825. The request: find out why
each one fails, and fix the test or the driver. See [spec](spec.md),
[plan](plan.md), [validation](validation.md).

## Problem

With `adbc.redis.flex=auto`, the default since #787, an ordinary `REDIS_URI`
harness on a Flex database (Flex v2 with Search on disk) runs in Flex mode.
The documented Flex procedures never set `REDIS_URI`
([flex-test-harness](../flex-test-harness/validation.md),
[software-acl-rest-harness](../software-acl-rest-harness/validation.md)), so
these tests had never run in that configuration. CI runs them on RAM. The
failures fall into three groups:

1. **Default-mode semi-join plans** (5 tests). `TestSQLSemiJoinWholeBuildByCost`,
   `TestSQLSemiJoinJoinedBodies`, `TestSQLSemiJoinParallelProbes`,
   `TestSQLSemiJoinResiduals` and `TestSQLSemiJoins` assert cost builds,
   adaptive per-row runs, or bounded and parallel page probes. Flex mode
   builds every semi-join whole before reading the outer rows: Flex snapshot
   reads ignore Search candidates, so a probe or a per-row run would read the
   inner side whole each time ([#639](../flex-semijoin-whole-build/intent.md)).
   This is the documented Flex plan, not a lost one. The fixtures are below
   the Flex keyed build's minimum inner size (#636), so that build does not
   apply either. Every result matched.
2. **A store in the wrong mode** (1 test, `TestSemiJoinSiblingsShareOneScan/default`).
   `visitTestPlan` took the mode from its caller, and the `default` subtests
   passed `false`. On a Flex database the harness connection had created its
   tables in Flex mode, which a default-mode store refuses. The same mistake
   is in `TestVisitSelectRowsStreamsPlainScans/default`, which the regex did
   not select.
3. **ACL Flex detection** (3 tests). On Redis Software the ACL harness needs
   `REDIS_SOFTWARE_API` and `REDIS_SOFTWARE_CONTAINER` for an owned
   single-database fixture. Without them it fails rather than skips, as the
   [ACL harness spec](../software-acl-rest-harness/spec.md) requires, and the
   Q9 run hadn't set them. With them set on a Flex fixture,
   `TestACLFlexCapabilityProbe` and `TestACLFlexReadOnlyUser` passed. However,
   `TestACLFlexDetection` still failed: it expected default mode from the
   documented driver user, which correctly detects Flex on a Flex database.

## Desired outcome

- On a Flex `REDIS_URI`, all nine tests pass; the ACL tests also need the
  management API variables. Each semi-join test still checks its results and
  asserts the plan Flex mode uses instead.
- `visitTestPlan` plans on a store in the harness connection's mode.
- `TestACLFlexDetection` expects Flex mode from the deciding user exactly when
  the management API reports Search on Flex.
- RAM runs keep every assertion they have now.

## Exclusions

- No driver changes. The Flex semi-join rule (#639) and Flex detection are
  correct as they are.
- The ACL harness still fails on Software when the management API is not
  configured or the cluster has more than one database.
- No inventory of the rest of the `REDIS_URI` suite on a Flex database, which
  no documented procedure or CI job runs.

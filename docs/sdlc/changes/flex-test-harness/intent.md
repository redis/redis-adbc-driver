# Intent

2026-12-02; base `claude/flex-auto-detect` (`8909aaf6`, #787), which is based on main `7c399af9`.
Requested by the project owner: "fix the harness gaps in #786". See
[spec](spec.md), [plan](plan.md), [validation](validation.md). Tracking: #786,
for #778's step 4 (run Flex in CI).

## Problem

Run against a Flex database (`REDIS_SNAPSHOT_URI`, `REDIS_SNAPSHOT_FLEX=true`
and `REDIS_FLEX_URI`, with no `REDIS_URI`), the Go suite fails 101 tests on main.
Earlier Flex work ran only focused selections, so the suite as a whole has never
passed on Flex, and CI can't run it. Two groups are driver bugs, filed
separately: unmanaged Arrow create/replace (#784, 15 tests) and the 64 MiB row
ceiling (#785, 1 test). The rest are gaps in the tests themselves:

1. **Harnesses that drop the Flex option** (13 tests). #787's detection at
   connect resolves these, because every connection now picks Flex mode
   itself.
2. **Inspection clients on the wrong database** (9 tests). `rawClient` uses
   `REDIS_ADMIN_URI` or `REDIS_URI` even for a harness opened on
   `REDIS_SNAPSHOT_URI`.
3. **Features the stopgap refuses** (34 tests): live HASH tables, ALTER TABLE,
   foreign indexes, CREATE INDEX and row IDs beyond 2^53. They fail with the
   refusal instead of asserting it.
4. **Fixtures that send commands Search on Flex lacks** (2 tests): `FT.ALTER`
   and an aggregate cursor.
5. **Assertions about plans Flex mode doesn't use** (22 tests): index
   candidates and masks, Search reducers, sort-capacity probes, late
   projection, the initial-scan permission fallback, and unmanaged Search
   projections. Once groups 1, 2 and 4 were fixed, five more tests reached
   such assertions, 27 in all.
6. **Not yet explained** (5 tests).

## Desired behavior

- The suite passes on a disposable Flex database, apart from #784 and #785,
  with every skip giving its reason.
- On Flex, a refused feature's test asserts the `Not Implemented` refusal and
  then skips. A plan test checks its results and, where one exists, the plan
  Flex mode uses instead.
- RAM runs keep every assertion they have now.

## Exclusions

- Driver behavior. No Flex mode refusal or execution path changes. #784 and
  #785 stay open.
- CI configuration (#778's step 4) is separate.
- Flex speed. The Flex plans this record notes (point reads with HGETALL, an
  in-memory unmanaged DISTINCT, per-page definition checks) are the stopgap's
  current design, not regressions.

# Specification

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Streaming the whole build (`visitSelectRows`, `go/query.go`)

`visitSelectRows(ctx, plan, params, visit)` calls `visit` with each row of the
plan's result, in the order `runSelect` returns them. It stops at the first
error, its own or `visit`'s, and returns it.

**The streaming case.** The plan is `streamable`, with no GPU request,
recursion, ORDER BY, LIMIT or OFFSET, and outside a retained allocation. Its
prepared scan reads through a cursor: not a `none` WHERE, an in-memory, live,
HASH-scan or pending-cleanup table, direct keys or late projection.
- It opens that scan (`openScan`), as `scan` does, and reads one page at a time
  (`scanIter.next`).
- It evaluates the select items on each row (`evalItems`), as `selectRows` does
  for such a plan, then visits the row.
- The page's rows are released before the next page. The iterator is closed
  on every return.

**Every other case** returns the same rows as before:
- a plan outside the streaming case runs `runSelect`;
- a scan that reads otherwise than through a cursor runs `selectScanned`.

The result is then visited row by row.

`buildSemiJoin` reads its decorrelated body through `visitSelectRows`, on its
isolated child executor as before. Its groups, distinct key values and row
count fill as rows arrive, and are stored on the result only when the whole
body succeeds:
- A body error stops the read and marks the result `failed`, as before.
- So does a key `semiKey` can't hash, or a residual value `keepResidualRow`
  refuses (`errSemiUnhashable`).

A failed build keeps no groups, and its outer rows run per row.

## Residual groups (`keepResidualRow`, `go/semijoin.go`)

An EXISTS group with residual conjuncts (`sj.resid`) now keeps residual
values, not whole rows. Each kept entry holds the row's inner residual values,
in `resid` order. `residualsHold` reads entry `i` for residual `i`.

The whole build and page probes (`probeSemiJoin`) record rows through
`keepResidualRow`. A refusal fails the build (`failed`) or the probe
(`probeFailed`), which then falls back per row.

**What is kept.** Values of one residual's class compare by their `eqKey`
(`sameEqClass`). So a value with the same key as a kept one answers every
comparison the same way. Given that:
- **A NULL residual value.** `inner op outer` is NULL, never TRUE, so the row
  can't satisfy the conjunction. It is dropped, but the key's group still
  exists: EXISTS is FALSE for that key, not unknown.
- **One `<>` conjunct.** At most two values with different keys are kept. An
  outer value equals at most one of them, so the group holds a value unequal
  to it exactly when some row does.
- **One `<`, `<=`, `>` or `>=` conjunct.** Only the extreme value is kept:
  - the least, for `inner < outer` or `inner <= outer`, or the mirrored
    `outer > inner` or `outer >= inner`;
  - the greatest, for the other orientations.

  If any row satisfies the comparison, the extreme does. It is compared with
  `compareValues`. A failed comparison refuses the row.
- **Several conjuncts.** Each distinct tuple of keys is kept once, in the
  group's otherwise unused `keys` map. A value without a key (`clsNone`)
  refuses the row.

IN groups, row-comparison groups and residual-free EXISTS groups record rows as
before.

## Unchanged

These don't change:
- planning, eligibility and the eager or per-page choice;
- probe bounds, page sizes and the union and term limits;
- evaluation, NULL semantics and fallbacks;
- statistics.

`subqueryStats.semiJoins` still counts each build. `r.rows` still counts the
body's rows with non-NULL keys.

## Acceptance

- **Kept rows decide like all rows.** For random groups of bigint, decimal
  (1.0 and 1.00), double (NaN, −0, 0, ±∞) and text values, with NULLs, the kept
  entries answer every outer value exactly as all rows do. The shapes are `<>`
  and each ordering operator in both orientations, and two multi-conjunct
  shapes. Each one-conjunct group keeps at most its bound: 2 for `<>`, 1 for an
  ordering operator.
- **Streaming reads incrementally.** On default and Flex managed tables,
  `visitSelectRows` returns exactly `runSelect`'s rows, in order, for these
  plans: plain, filtered, residual, NULL-only, empty, ordered, limited and
  distinct. Stopping after the first row sends less than half of a full read's
  Redis commands. With the materializing path forced, that check fails.
- **Existing suites pass:** semi-join, residual, Flex whole-build, parallel
  probe and subquery suites, under `-race` for the semi-join ones, and the full
  package.
- **SF1 Flex.** Q21 returns and validates against DuckDB. It had not finished
  on main.

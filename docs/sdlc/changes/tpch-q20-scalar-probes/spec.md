# Specification

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Eligibility (planning, `planScalarProbe`)

A planned, correlated scalar subquery gets a scalar probe (`Subquery.scalar`)
when all of the following hold:
- **Shape.** It has one non-star item and is an aggregate over one stored
  table. That excludes views, lazy or in-memory relations, joins, derived
  tables, `VALUES` and FROM functions.
- **No clauses that change the result per key.** No GROUP BY, GROUPING SETS,
  HAVING, ORDER BY, LIMIT/OFFSET, DISTINCT/DISTINCT ON, windows, QUALIFY,
  outer-level aggregates or set operations. It is not row-compared, and it
  has no semi-join plan.
- **No volatile functions** in its WHERE or item.
- **Its aggregates are order-free.** The item computes at least one aggregate,
  and only these, with no ORDER BY or WITHIN GROUP:
  - COUNT;
  - SUM or AVG of an integer or decimal;
  - MIN or MAX of an integer, boolean, date, non-CHAR alias-free string, or a
    decimal column with a declared precision.

  MIN and MAX keep the last of equal values. Equal floats, intervals, CHAR,
  uuid text, timestamps and decimal expressions can print differently, and
  a grouped run may read rows in another order than a per-key run.
- **Correlation only through equalities.** Its WHERE splits into *pairs* and
  the *rest*:
  - A pair is a top-level conjunct `inner = outer`, either way round. The
    inner side is a column of the table, of integer or date kind and no
    whole-row reference. The outer side is a column of the immediately
    enclosing query (`up == 0`), of the same equality class.
  - The rest holds no subquery.
  - The body's outer references are exactly the pairs' (`outerUses ==
    len(pairs)`), so nothing else in the WHERE or the item reads the outer row.
- **At least one pair is probe-able:** its inner column is indexed with a
  plain field name, so a union of its values is a Search query.
- **Planning the two derived plans succeeds,** with no enclosing scopes:
  - **grouped:** `SELECT inner_1, …, inner_n, item FROM t WHERE rest GROUP BY
    inner_1, …, inner_n`;
  - **empty:** `SELECT item FROM t WHERE FALSE`.

  The grouped plan's item type and the empty plan's must equal the
  subquery's. Each inner item type must share the pair's equality class.

## Sites (`scalarProbeSites`)

On each scan, the residual's scalar-probe subqueries become sites, one per
subquery:
- The **prefilter** is the residual's top-level conjuncts that hold no
  correlated subquery.
- The **domains** are its uncorrelated `x IN (subquery)` conjuncts (not NOT
  IN) with one result column. Here x is a column of the scanned query that
  equals a probe-able pair's outer column.

## Probing (`probeScalar`), per scanned page

Both the scan iterator (`scanIter.keep`, after its semi-join probes) and the
in-memory scan path call it for each site and decoded page.

1. **Pending keys.** For each row whose memo key (`subqueryMemoKey`, the same
   key `subqueryRows` uses) is not memoized yet and whose prefilter is true,
   it records the pairs' outer values. A NULL outer value marks the key as
   matching no row.
2. **The probe column.** It is chosen once per executor:
   - If a pair has a domain with 1–16,384 distinct non-NULL values
     (`scalarProbeDomainMax` = `flexDemandTermsMax`), every domain value is
     probed now.
   - Otherwise it is the probe-able pair with the most distinct pending
     values, the first on a tie. That column best separates the page's keys,
     so a probe reads about the page's own groups. A low-cardinality column
     would need fewer terms but could read most of the inner table.
3. **Batches.** The not-yet-probed values of that column are cut into batches
   of at most `semiProbeKeys` (256). Each batch is the grouped plan with `AND
   (inner = v1 OR … OR inner = vk)` added to its WHERE.
   - For an integer column, every value must coerce to the column type within
     ±2^53, and `unionQuery` must accept the batch. Otherwise probing stops.
   - Batches run through `runSemiProbes`: on parallel workers when the worker
     budget allows, under its existing rules.
   - Each result row's inner key tuple (`semiKey` per pair, in the pair's outer
     type) maps to its item value.
   - A NULL inner value is skipped, since `inner = outer` never holds for it.
   - A duplicate tuple, a failed batch or batch that didn't run, or more than
     2^20 groups (`scalarProbeGroupsMax`) stops probing.
4. **The empty value.** The empty plan runs at most once, if some key needs it,
   and must return exactly one row of one value.
5. **The memo.** For each pending key:
   - a NULL key gets the empty rows;
   - a key whose probe value was probed gets `[[group value]]` if its tuple has
     a group, else the empty rows;
   - any other key is left for the per-row path.

Once probing stops (`failed`) for a subquery in an executor, every later key
runs per row. The per-row path then reports results and errors as without
probes. `subqueryStats.scalarProbes` counts batches that ran.

## Why a group is exact

- **The same rows.** A key's per-row run reads the rows that satisfy `rest AND
  inner_1 = o_1 AND … AND inner_n = o_n`. The batch reads `rest AND (inner_p =
  v …)` and groups by every inner column. So the group for (o_1, …, o_n) has
  exactly those rows, once the probe value o_p is in the batch.
- **The same keys.** Integer and date `=` agrees with grouping and with
  `semiKey`, the semi-join's key.
- **The same value.** The item's aggregates don't depend on input order, so
  the group's value equals the per-row run's.
- **Keys with no rows.** A key with no group gets the body's value over no
  rows: COUNT 0, SUM/MIN/MAX/AVG NULL, and the item expression evaluated on
  those.

## Acceptance

- **Agreement with per-row runs.** Results match per-row runs (the same body
  with a volatile `RANDOM() >= 0` conjunct) for these shapes: Q20's with an
  IN domain; COUNT over keys with no rows; NULL outer keys; one pair; an
  aggregate inside an expression; and the outer column on the left.
- **Probing, not per-row runs.** Those shapes probe, with at most the IN
  body's run left. The domain shape probes its 300 values in 2 batches. With
  no domain, the high-cardinality column is probed page by page.
- **Refused shapes run per row:** a float SUM or MAX, LIMIT, an expression
  in the equality, and a non-equality correlation.
- **Keys beyond exact doubles.** An integer key beyond 2^53 stops probing and
  still matches only itself.
- **Both modes.** The test passes in the default mode and with the Flex
  option, on the RAM test database. Its Flex subtest passes on the Flex test
  database.
- **Existing suites.** The semi-join, subquery and scalar-cohort suites and
  the full package pass.
- **SF1.** Q20 on SF1 Flex validates against DuckDB, with far fewer Redis
  commands and less time than main208's 434.6 s.

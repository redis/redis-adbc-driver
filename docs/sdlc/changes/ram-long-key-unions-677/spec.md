# Spec

2026-12-08; see [intent](intent.md), [plan](plan.md) and
[validation](validation.md).

## The limit

`keyUnionLimit` (`go/key_union_limit.go`) is the most values a pushed union
on a column may hold. It is `maxUnionTerms` (1,000), except on RAM (not Flex
mode) for a column with a TAG key mirror in every published index
(`keyTagMirror`, which is #900's `keyTagIndexed`). There it is
`keyTagUnionLimit` of the table's row images:

    min(keyTagUnionTermsMax, max(maxUnionTerms, rows / keyTagUnionRowsPerTerm))

with `keyTagUnionTermsMax` = 16,384 and `keyTagUnionRowsPerTerm` = 8.
`snapshotRowImages` sums the row versions that the metadata records for each
segment (`snapshotSegments`, the table's own included), so the limit reads
nothing from Redis. A table of at most 8,000 row images keeps 1,000 and sends
no FT.INFO for it.

- **8 row images per key**: a scan reads a row image in 6–8 µs, and a long
  mirror union fetched each key's row in 17–32 µs. At 8 a union at its limit
  costs about a quarter of the scan on 100,000 rows; it broke even at about 2
  row images per key there and 8 on 1,000,000 rows.
- **16,384 keys at most**: Search's cost per TAG term grows with the union,
  and reads that split a table into 65,536-row partitions (parallel
  aggregates and top-k) evaluate the union again in each, so their cost grows
  with its square. On 1,000,000 rows the slowest measured shape, a
  partitioned `ORDER BY … LIMIT 10`, took 1.1 s at 16,384 keys, 3.5 s at
  32,768 and 11.5 s at 65,536, slower than without the union. A union of
  16,384 unique keys also fits a complete candidate read (131,072).

The measurements are in [validation](validation.md).

## Long unions

`longKeyUnionQuery` builds a union of more than `maxUnionTerms` values on a
column. It refuses more than `keyTagUnionTermsMax` values before converting
any, then more than `keyUnionLimit`. It uses `keyUnionQuery` and accepts only
a union on the mirror. In it, runs of consecutive keys are NUMERIC ranges
only while there are at most `maxUnionTerms` runs (`keyTagUnionQueryRuns`),
else every key is a TAG term. `keyTagUnionQuery`, used by Flex's fact key
demand, keeps its `flexDemandTerms` runs.

`longUnionFits` then checks that a complete candidate read
(`snapshotCandidateScan.readCompleteUnion`, #631) would take the union's
candidates. Otherwise row-ID windows would each evaluate the whole union
again: 65,536 `cust` keys (262,144 of 1,000,000 rows) ran for more than ten
minutes that way, against 6.2 s for `main`'s scan. For a union of at least
`snapshotUnionCompleteTerms` (64) alternatives, it counts the candidates
(`FT.SEARCH … NOCONTENT LIMIT 0 0`) in each published segment whose recorded
row images exceed what such a read takes: `snapshotUnionReadRows`, the least
of `search-max-search-results`, 131,072 and 16 MiB / (prefix + 20 bytes).
Segments the statement owns are skipped, as the candidate read skips them.
Too many candidates or a partial-result warning, and the union is not pushed:
the plan is `main`'s. A Search error is returned. On 1,000,000 rows the count
adds about one union evaluation to each long-union statement (29 ms at 16,384
keys).

Callers:

- **Literal lists**: an `IN` list or OR chain of equalities
  (`unionTerm`'s `OR` case) of more than `maxUnionTerms` leaves calls
  `orUnionTerms` with `long`, which builds only the unions `longKeyUnionQuery`
  accepts. For a literal row `IN` list, a column without a mirror is left to
  the residual. A key demand (`keyDemand`) over its limit is still refused.
- **`IN` subqueries** of more than `maxUnionTerms` rows (`unionTerm`), up to
  `keyTagUnionTermsMax`.
- **Row `IN` subqueries** (`rowInTerm`), per column.
- `disjunctionTerm` still refuses more than `maxUnionTerms` disjuncts.

`planWhere` keeps every pushed union's predicate in the residual, so the
fetched rows are checked against the whole list (its hash set) with SQL's
NULL semantics. NUMERIC unions, unmirrored columns, Flex, streamed join
demands, semi-join probes and native join lookups keep their limits.

## Binding

`checkRecords` (`go/record.go`) rejects Map/Union values where an operator
cannot take them. It asked `mayUseTagged` at each operator, which walks the
operator's operands: quadratic in a long OR chain. It now asks once for the
whole expression: a part can use such a value only if the whole can. The
errors and their order are unchanged. Binding 10,000 values took about 4 s
before (in every build) and is now linear.

## Tests

- `go/key_union_limit_test.go` (new): `TestKeyTagUnionLimit` (the formula and
  its bounds, `keyTagUnionTermsMax` within the complete read),
  `TestSnapshotRowImages`, `TestKeyUnionLimitChoice` (RAM with and without
  the mirror, an unmirrored older segment, Flex, no store, a small table
  without FT.INFO), `TestLongUnionFitsWithoutCount`,
  `TestLongInListUsesTagMirror` (exact TAG query with NULL and non-integer
  values left out, the limit and one over it for two table sizes, NUMERIC
  runs up to `maxUnionTerms` then TAG terms, a key demand refused),
  `TestLongRowInListUsesTagMirror` and `TestCheckRecordsLongOrChain` (50,000
  equalities in under 2 s; 21.7 s before the fix).
- `go/key_union_limit_integration_test.go` (new): `TestSQLLongInListTagMirror`
  checks pushdown (or not, with Flex), the hash-set probes and the results of
  `COUNT`, `SUM`, `IN` with NULLs and keys past the table, residual conjuncts,
  `NOT IN`, a row `IN` list, an `IN` subquery, a list over the limit, `UPDATE`
  and `DELETE`. Its `candidate count` subtest lowers an inspection store's
  result cap to 100 so that `longUnionFits` counts and refuses 1,498
  candidates, accepts a union with none, and counts nothing under the
  default cap.
- `TestSQLRowValueScale` (`go/rowvalue_integration_test.go`): on RAM its
  2,000-row literal row `IN` list over 20,000 rows is now a union on `k1`'s
  mirror, so only the ten rows of each listed `k1` probe the hash set.

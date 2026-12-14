# Spec

2026-12-08; see [intent](intent.md) and [validation](validation.md).

## Why the dimension was read whole

`streamJoinPages` (`go/join_stream.go`) picks a streamed star or snowflake
shape (`planStarShape`, `planSnowflakeShape`) from stored row counts alone.
The fact is the item with the most stored rows (`starRows`), and a snowflake
needs at least `snowflakeMinFactRows` (65,536). A join it admits never reaches
`runJoin`. That is where `joinOrder` would start from the item with the fewest
counted candidates, and where `nativeJoinLookups` would fetch the next table
by at most 1,000 distinct keys.

The streamed shape prepares every dimension before it reads the fact. Key
demand flows one way only, from dimension to fact (`starFactDimensionDemand`).
A dimension without a filter of its own is read whole. Its keys (250,000
customers) are too many to demand of the fact. Neither the fact's own filters
nor its few rows ever restricted the dimension.

## Fact-first read

`readFactFirst` (`go/join_fact_first.go`, new) runs in `streamJoinPages`,
after the shape is planned and before any dimension is read. It reads the
fact first when all of these hold:

- Flex is off, and `factFirstRows` (4,096) is not negative. Tests set it to
  -1 to keep the streamed plan.
- The fact is a stored table: not an in-memory item, and not a view.
- `factKeySet`: a conjunct of the fact's filters bounds an indexed column to
  a key set of at most `maxUnionTerms` (1,000) constants. That is an
  equality, or an OR whose every operand has an equality on that column, as
  `IN` lists, row `IN` lists and key demands are written. A range or another
  residual doesn't qualify. Its candidates could be most of a large fact.
- `factKeyDemandable`: some dimension's join column can be restricted by the
  fact's keys (`factKeyColumn`). It must be an indexed integer or date column
  of a stored table, the key types `starFactDimensionDemand` already demands.
- The fact's filters, planned by `planWhere`, count at most `factFirstRows`
  candidates. The count is the upper bound `joinOrder` uses: a known key list,
  `countSnapshotCandidates` for a snapshot table (when `snapshotIndexable`),
  or `countMatches`. A `*` query is never counted.

A planning or count error that isn't cancellation keeps the streamed plan,
which reports the error itself when it reads the fact. A count only selects a
plan, like `broadSnowflakeFact`'s. The fact's rows are read through the
shape's item reader with their filters and residual, and copied, since a
page's row maps need not outlive its callback.

An empty fact returns no rows without reading any dimension. This holds for
every join type the shape admits, since the fact is the preserved side.

## Fact key demand

`factKeyDemand` filters each dimension by the fact rows' keys. For each join
column `factKeyColumn` admits, it collects the distinct non-NULL `joinKey`
values of the paired fact column. It writes them as `keyDemandExpr`, an OR of
equalities marked `keyDemand`. `unionTerm` reads that as a key union of at
most `demandTermLimit` terms (1,000 on RAM), on the column's TAG key mirror
where it has one (#900). `planWhere` keeps every union term in the residual,
so the filter is exact.

- A dimension row outside the demand equals no fact row's key, so no
  dimension, inner or outer, loses a match. The probes still compare every key
  and keep their NULL handling: a NULL fact key matches nothing, and a `LEFT`
  dimension extends it with NULLs.
- No non-NULL key at all gives `FALSE`.
- More than `demandTermLimit` keys leave the column unfiltered. So do a
  missing value, a value of another type, or one `joinKey` can't key.
- The demand is added to a single-table dimension's filters, or to a
  snowflake branch's root (`branch.items[0]`, where `snowflakeBranchPlan`
  puts it). The branch then plans its own join from that root.
- The dimension is no longer `unfiltered`. It is marked `factKeyed`, so
  `scanParallelDimension` reads it serially, without the row-sequence read
  and candidate count of the chunked reader.

After the dimensions are prepared, the kept fact rows are probed in place of
the fact read. The fact prefetch, the dimension-to-fact demand and the
parallel fact reader are skipped. A spilled join (`joinSpilledFacts`) still
reads the fact again by partition, with the dimension demand. Cancellation
is checked while keys are collected, and by every read as before.

The execution diagnostics plan gains `fact_first_rows` and
`fact_keyed_dimensions`. A star shape read fact-first also reports its kind,
fact, dimension count and dimension rows.

## IN-list planning

`impliedJoinConjuncts` (`go/join_common.go`) derives conjuncts implied by a
join's WHERE for each item's pushdown. For an OR it intersects the implied
conjuncts of both branches. An `IN` list is a left-deep OR chain of
equalities. Each level built one more copy of the list and walked every
earlier one, so planning time was cubic in the list's length: a 1,000-value
`o.id IN` list in a join planned for about 2 s locally. An OR that
`literalDisjunctionColumn` reports as a literal list on one column now implies
only itself. `literalDisjunctionColumn` also returns as soon as its left side
is not such a list, instead of walking the right side first.

## Tests

- `TestFactKeySetShapes` (`go/join_fact_first_test.go`, new) covers a key set
  as an equality (either side), an `IN` list, a row `IN` list, a key set
  inside a conjunct, and `maxUnionTerms` operands. These are not key sets: one
  operand over the limit, a range, an OR of two different columns, an
  unindexed column, a column-to-column equality, `<>`, and no filters.
- `TestFactKeyDemandFiltersDimensions` checks the demand's rows by
  evaluation, `FALSE` for NULL-only keys, and the branch root's filter. It
  checks that these leave the column unfiltered: keys over the limit, a
  mistyped or missing value, an unindexed column, and a string key.
- `TestImpliedJoinConjunctsInListIsItself` (`go/join_common_test.go`): a
  2,000-value list implies and pushes only itself, and a Q19-like OR of
  conjunctions still implies its common equality and an `IN` list for
  `p_size`. Before the fix it produced 2,000 conjuncts in 35.8 s.
- `TestSQLStreamedJoinSmallKeyedFactReadsFirst`
  (`go/join_fact_first_integration_test.go`, new, skipped on Flex). It runs
  inner, `LEFT`, grouped (star), snowflake (with a nation branch), equality
  and empty-fact joins over a fixture with duplicate, missing and NULL
  dimension keys and NULL fact keys. The streamed plan uses the parallel
  dimension reader. Each result must equal the eager join's and the streamed
  plan's without the fact-first read, and must report the expected fact rows
  read first. It must also process fewer than 100 rows, where the plan before
  processed at least 400. A key set over a lowered limit and a range keep the
  streamed plan unchanged. Before the change, `fact_first_rows` was missing
  from the plan.

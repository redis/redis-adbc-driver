# Specification

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## The parallel-predicate check (`snowflakeParallelCheck`, `go/join_snowflake.go`)

`snowflakeParallelPredicate(x)` admits a predicate for parallel snowflake
readers. Its answer is unchanged:
- true when `x` is a constant (`isConstant`) holding no subquery;
- otherwise, for `NOT y`, the answer for `y` (false for another unary
  operator);
- for `AND`, `OR` and the comparisons `=`, `!=`, `<>`, `<`, `<=`, `>`, `>=`,
  the answers for both operands;
- for `LIKE` and `ILIKE`, the answers for every argument;
- otherwise `parallelPredicate(x)`.

It used to test the first rule with a walk of `x` at every node it recursed
into. `snowflakeParallelCheck` returns the answer and whether `x` is a
subquery-free constant together:
- For a `Unary` or `Binary` node, it combines its operands' results. These
  are exact: `walkExpr` visits only the operand of a `Unary` and the two
  operands of a `Binary`, and neither node kind makes an expression
  non-constant or is a subquery.
- Every other node is checked with the same walks as before.

A left-deep chain of `n` terms is then walked once rather than once per
level. TPC-H Q9's fact predicate holds its 10,664-key demand as such a chain,
and the check runs on the statement goroutine before the fact's read.

## When the fact's read starts early (`factPrefetchReady`)

A streamed snowflake join prepares its dimensions one at a time, in
`snowflakeSidewaysPlan` order, and then reads the fact. With Flex, the fact's
read starts with its complete candidate read (`flexReaderPlan`): a Search
query built from the fact's own filters and the key demand the prepared
dimensions put on it (`starFactDemand`).

Before preparing dimension `order[next]`, the join predicts whether the
dimensions still to come will change that query. It expects no change when
each of them is either:
- an outer dimension, which never adds a demand; or
- an unfiltered dimension, with nothing filtered in its snowflake branch,
  whose root table has a stored row count above `maxUnionTerms` (1,000).
  `starFactDimensionDemand` gives an unfiltered dimension a demand only when
  its join keys have at most 1,000 distinct values (or none: an empty
  dimension makes the query false), so a large one usually adds none.

This is only a prediction: a large unfiltered dimension with few distinct
join keys still adds a demand. Exactness comes from comparing the final query
(below), not from the prediction.

The check also requires:
- at least one dimension prepared already (`next ≥ 1`) and one still to come;
- no residual cross keys between dimensions (`crossKeys`), which can drop
  rows of a prepared dimension after a later one is read;
- that no dimension has spilled.

TPC-H Q9 is ready after its first dimension: part has `p_name LIKE
'%green%'`; supplier (⋈ nation), partsupp and orders are unfiltered with
10,000, 800,000 and 1,500,000 rows.

## The early read (`startFactPrefetch`, `go/join_fact_prefetch.go`)

When the check passes, the join computes the fact's query exactly as
`scanParallelStarFacts` does: the fact's filters and the current dimension
demand (`starFactDimensionDemand` with `demandTermLimit`), through
`planWhere`. It starts the read only when:
- the join is a snowflake, the fact is large with Flex (`largeFactDemand`)
  and eligible for parallel table reads;
- the predicate is safe for parallel snowflake reads, and the plan is a
  Search query (not `none`, an exact key list, empty or `*`).

The read is `flexReaderPlanOn`: `flexReaderPlan` for the store, with no
executor state, on its own goroutine. It uses the statement's context, and so
its snapshot pin, and is never cancelled by the join: cancelling a command's
context interrupts every socket of the execution
([#654](https://github.com/redis/redis-adbc-driver/issues/654)). A panic in
the read is re-raised by the goroutine that waits for it.

The demand limits (`flexFactDemandLimit`) are now set before the dimension
loop rather than after it. They depend only on stored row counts, so their
values are the same.

## Using it (`factPrefetch.result`)

`scanParallelStarFacts` computes the fact's query as before. If a prefetch was
started for the same query text, it waits for it and uses its candidates,
bounds, over-budget flag and error, exactly as its own `flexReaderPlan` call
would have returned them. Otherwise it reads as before and the prefetched
result is discarded.

**Why the result is the same.**
- The query text is compared byte for byte, so the two reads are the same
  Search queries over the same table view.
- Both run under the statement's snapshot pin. Managed tables are read from
  immutable generations, so the complete candidates, counts and directory
  proofs are the same whenever they are read during the statement.
- Candidates are only candidates: every row is still fetched, resolved for
  newest-version visibility and checked against the full predicate. The
  join's probes and residual predicates are unchanged.

Every exit from the join (success, error or panic) waits for a started read,
so no read outlives its statement's execution. An unused read holds no
resources beyond its memory.

Diagnostics:
- the snowflake plan records `fact_prefetch_after_dimensions` (how many
  dimensions were prepared before the read started);
- the parallel streaming star join plan records `prefetched_candidates: true`
  when it used the early read.

## Unchanged

- **Planning:** the join order, demand limits and terms, union batching,
  candidate budgets and the choice of fact reader. The parallel-predicate
  check gives the same answers.
- **Rows:** visibility, NULLs, exact values and residual predicates.
- **Other cases:** RAM mode, outer joins, star (not snowflake) joins, joins
  with cross keys or a spilled dimension, and snowflakes whose later
  dimensions are filtered or small.

## Acceptance

- **The check's answers.** Over every combination of 15 leaves (columns,
  outer references, literals, casts, correlated and uncorrelated subqueries,
  `LIKE`, other and volatile functions, `IS NULL`), 2 unary and 8 binary
  operators to two levels, and a sample at three, the check gives the walked
  check's answer. With a `Binary` taken as constant when either operand is,
  the test fails.
- **Its cost.** A 20,000-key demand is checked within a second; the walked
  check takes several, and the test fails with it.
- **Readiness.** The Q9 shape is ready after 1, 2 and 3 dimensions, not
  before the first or after the last. A filtered dimension still to come, an
  unfiltered one of at most 1,000 rows, a missing row count and cross keys
  each delay or prevent it; an outer dimension does not.
- **A wrong prediction costs only time.** When a later dimension does add a
  demand, the prefetched read goes unused and the fact is read again.
- **Result use.** A prefetch for another query is not used and not waited
  for. The matching one returns the read's own result and error. A panic in
  the read is re-raised by the waiter.
- **Through SQL, against Redis Flex.** A Q9-shaped snowflake (filtered part;
  supplier ⋈ nation, partsupp and orders unfiltered and above 1,000 rows)
  returns the eager join's exact result, as a parallel streaming star join
  over complete Flex candidates with `prefetched_candidates`, and its large
  key union starts before the last dimension's last read. When orders has
  only 9 distinct keys, which adds a demand, the read still starts after
  part but is not used: that small demand is not a large Flex demand, so the
  serial streamed join reads the fact, and the result is still exact. With
  the prefetch disabled, the test fails.
- **Existing suites pass.**
- **SF1 Flex on EC2.** Q9 validates against DuckDB and is faster than main,
  measured in ABBA order with 4x QPF verified before and after.

# Spec

2026-11-30; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## One statement cache per merge shard

**`mergeAggregateShards`** (`go/partitioned_aggregate.go`) runs the exact aggregate's 16 merge shards. It is the loop that `partitionedAggregate` ran inline, moved into a function so a test can drive it.
- Before it starts the shards, it makes one shallow copy of the executor per shard, each with a new `execCache`. The partition workers already get the same kind of copy.
- Each shard's `reduceTupleRuns` runs on its own copy, so its `HAVING`, group-key and output evaluations use its own cache.
- The copies share everything else with the statement's executor, as before: the store, session, diagnostics, aggregate metrics, worker budget and outer scope.
- The copies are made on the coordinating goroutine before any shard starts, so no copy races with a write to the executor.

**`HAVING`'s uncorrelated subqueries** are still evaluated once, on the statement's cache, before the merge (`havingSubqueryValues`). That happens whenever a tuple was spilled, and a shard has runs only then. So the shards never see a subquery, and the fresh caches need none of the statement's materialized subqueries, `WITH` queries or catalog snapshot.

**Cost:** 16 executor copies and caches per exact aggregate. A `HAVING` IN list's hash set is built once per shard (at most 16) instead of once per statement. It is built from constants.

**Results:** unchanged. Every shard evaluates the same expressions with the same parameters; only the cache entries are its own. Evaluation errors are handled as before: a shard's error cancels the others, and `partitionedAggregate` handles it as it did.

**Why not a mutex on the cache:** as in [#747](../star-residual-inlist-race/spec.md), each cached `inList` holds lazily written state of its own (`safe`, and its `inSet`'s `built`, `keys` and `numAsFloat`). A lock on the maps would leave those shared, and locking every lookup would add synchronization to every OR evaluation of every statement.

## What a merge shard can reach in the cache

A shard evaluates three kinds of expression. `tupleAggregateShape` admits only these:
- **`HAVING`** (`tupleHavingExpr`): the plan's aggregates, literals, AND, OR, NOT, unary `+` and `-`, comparisons, `+ - * /`, and uncorrelated scalar subqueries (values by then).
- **Group keys** (`tupleInputExpr`): columns, literals, checked integer arithmetic, `LENGTH`, `DATE_PART`, `EXTRACT` and `REGEXP_REPLACE`.
- **`ORDER BY` keys**, for top-K pruning: group keys, grouped columns, literals and the plan's aggregates.

| `execCache` field | Reached by a merge shard? |
|---|---|
| `inLists` (with each list's `safe` map and `inSet`) | **Yes:** every OR evaluation in `HAVING` (`evalInList`). Now per shard. |
| `literalTypes` | **Yes:** an untyped literal operand of `+ - * /` in `HAVING` (`literalOperandType`). Now per shard. |
| `branchTypes` | No: no `CASE`, `IIF` or `COALESCE`. |
| `sub`, `scalarCohorts`, `inSets`, `rowSets`, `memo`, `semi`, `extremes` | No: subqueries are values before the merge. |
| `ctes`, `inlineFacts`, `setOnly`, `derived`, `materializing`, `working`, `catalog`, `loaded`, `colReads` | No: no relations or name resolution. |
| `prefixes`, `paramHints`, `usedTemp`, `viewDepth` | No: planning and describe only. |

`REGEXP_REPLACE` compiles its patterns into a process-wide cache that has its own mutex (`regexpCache`), so it was already safe.

## Not covered

- **Other parallel evaluation paths** are not changed or re-audited here. #747 audited the streamed join residuals, and the parallel top-K, aggregate partition and dimension readers already copy the executor with a new cache per worker.
- **A SQL-level reproduction against Redis** was not part of #748, whose test drives the merge shards in-process with a hand-built plan. A follow-up reproduced the race with SQL on Software Flex; see [validation](validation.md#sql-on-software-flex-follow-up).

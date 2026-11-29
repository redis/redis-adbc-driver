# Spec

2026-11-29; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## A large fact's key demand (`flexFactDemandLimit`)

With Flex, outside a correlated subquery's streamed join (`largeFactDemand`), each dimension of a streamed join gets its own demand limit before its fact key demand is built:

```
fanout = ceil(factRows / dimRows)
limit  = max(flexDemandTerms, min(flexDemandTermsMax, factRows / flexDemandRowsPerTerm, flexSharedCandidates.rows / fanout))
```

- **Row counts:** `factRows` and `dimRows` are the rows of the fact's table and of the dimension's root table (`starRows`). Without either, the limit stays `flexDemandTerms` (4,096).
- **`flexDemandTermsMax`** is 16,384 terms, about 3.6–4.2 s of Search on the SF1 shard.
- **`flexDemandRowsPerTerm`** is 64: a term costs about as much Search time as reading 50–60 fact rows warm, and far less than reading them from flash.
- **The budget term** bounds the demand's expected candidates: a fact row per term for each dimension row the fact has. For a foreign-key fact, that is the dimension's average fan-out; when the fact column is the fact's own key, as for Q18's `cd2`, it overestimates.
- A demand that selects more candidates than the budget costs its Search evaluation, and then the fact is read whole, as without the demand.

Unchanged:
- A dimension proven unfiltered keeps `maxUnionTerms`.
- Without Flex, and in a correlated subquery's streamed join, `maxUnionTerms` remains.
- `unionTerm` accepts a key demand of up to `flexDemandTermsMax` terms under the same conditions. Other unions keep their limits.

## A large table in a small table's branch

In `planSnowflakeShape`'s spanning tree, built by layers from the fact:
- A large table is one with at least half the largest table's rows, as for the fact's choice.
- When a large table would join the next layer, and another table of that layer that is not large also joins it, the large table waits one layer.
- It then hangs off a table of that layer: the one with the most rows, as before.
- Its branch then reads it by that table's keys (`starFactDimensionDemand`), instead of reading it whole as a dimension of the fact.
- The edge it no longer uses, such as Q85's status equalities, becomes a residual, checked on complete rows.

Results are unchanged: every edge outside the tree is checked as a residual, as before.

## Not covered

- **Other whole reads.** Q35 joins all 100,000 customers to `customer_demographics` before its `EXISTS` filters; Q64 reads all of `catalog_sales` for its `cs_ui` CTE. Either way, a whole read stays.
- **Choice of the fact.** It is unchanged.

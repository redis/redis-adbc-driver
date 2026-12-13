# Join multiplicity and witness key groups

A projected inner join can use TABLEJOIN PLAN.V5 for same-relation integer
and date comparisons. The grouped outer path binds COUNT(*) over a single
final group with only total relational predicates and eligible correlated
witnesses. Add the outer witness operands as temporary group keys.

Evaluate SQL EXISTS and NOT EXISTS on each partial group, merging multiplicity
into the final group only when all predicates pass. The plan retains standard
SQL NULL and duplicate behavior. Unsupported projection fields, operators,
cardinality, or capability use the existing path. Both EC2 profiles include
the same projected TPC-H order status and supplier name columns.

[Intent](intent.md) · [Plan](plan.md)

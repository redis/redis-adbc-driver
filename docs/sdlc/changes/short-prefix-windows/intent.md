# Reduce work for short window partitions

The December 13 PostgreSQL comparison showed TPC-DS Q51 still spending
substantial time after the grouped join. Short integer and date partitions
currently use the general sort comparator. Prefix-only ROWS aggregates also
allocate peer arrays even though they consume partition positions.

[Specification](spec.md) · [Verification plan](plan.md)

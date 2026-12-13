# Candidate ranges for parallel snowflake reads

Eligible pinned, single-generation RAM Arrow scans retain their Search predicate when the count is between one eighth and one half of the row-ID range. The same workers scan disjoint bounded ranges. Candidate scans use the existing 4,096-row filter window as their target grain to amortize Search startup. Search only supplies candidates. Snapshot visibility, HASH identity and exact SQL predicate checks still determine which rows reach the join in row-ID order. The snowflake pure-predicate proof excludes expressions that can raise an evaluation error before filtering. Other selectivities, Flex and multi-generation inputs use their existing paths.

`REDIS_ARROW_PARALLEL_SNOWFLAKE_INDEX_RANGES=0` selects the control. The `parallel_snowflake_candidate_chunks` counter records worker scans that opened a bounded Search candidate iterator.

[Intent](intent.md) · [Verification plan](plan.md)

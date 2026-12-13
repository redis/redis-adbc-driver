# Date bounds and compound snowflake buckets

A prepared, constrained inner date dimension supplies an extremum for a strict or inclusive date inequality with an integer-day shift. The existing date arithmetic guard remains authoritative. When the new bound is representable and Search estimates at least one quarter of the other dimension's rows can be skipped, read that dimension through its indexed predicate and check the original joined comparison. The selective fixture exercises this path with `REDIS_ARROW_SNOWFLAKE_DATE_SIDEWAYS=1` and reports `snowflake_date_sideways_demands`. It is opt-in after the canonical Q72 gate comparison increased latency in the matched EC2 study.

For integer cross-branch equalities, build one bounded supplemental index on the target's single integer fact key and its cross key. Only singleton source matches constrain the probe. Preserve target duplicate order, skip SQL NULLs, and keep the original chain for ambiguous source matches. The control is `REDIS_ARROW_SNOWFLAKE_CROSS_KEY_PROBE=0`. `snowflake_cross_key_build_rows` records rows considered for the index and `snowflake_cross_key_lookups` records narrowed fact probes.

[Intent](intent.md) · [Verification](plan.md)

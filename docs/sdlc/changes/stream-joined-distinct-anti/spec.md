# Streamed joined distinct count contract

- Admit simple groups with a single integer-column `COUNT(DISTINCT)` on an eligible managed inner join and a direct, uncorrelated `NOT IN` over the same key.
- Reuse the existing streamed join and Arrow bitmap eligibility. Apply a bounded set of exclusions in the accumulator, so an unsupported exclusion predicate does not displace the fact's bitmap filter.
- A NULL exclusion produces no qualifying rows. Empty exclusions retain NULL outer keys, which still contribute zero to the distinct count. Duplicate keys count once per group.
- Keep no more than 65,536 groups or distinct group/key pairs. Ineligible or oversized inputs use the ordinary aggregate path.
- Set `REDIS_ARROW_STREAMED_DISTINCT_ANTI=0` for the previous behavior. The demo uses the `streamed_distinct_keys` statement metric to prove selection.

[Intent](intent.md) · [Verification plan](plan.md)

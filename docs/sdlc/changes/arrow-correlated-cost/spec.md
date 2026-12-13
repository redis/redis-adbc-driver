# Bounded pair statistics

The driver collects pair frequencies while publishing a managed projection. It attempts up to eight pairs in projection column order on projections of at most 128 Ki rows. Eligible columns have bounded single-column distributions for integer, date, or short text values. A recorded pair has at most 64 distinct non-NULL tuples. It stores the exact distinct count and joint frequencies for values already in both single-column common-value lists. Frequencies refer to positions in those lists. The shared metadata exposes no additional source values. The projection row count includes rows containing NULLs when it converts matching counts to selectivity.

The multiway join cost model takes non-overlapping joint equality estimates for supported literal predicates and can use the distinct tuple count to estimate the fanout of a two-column build key. It uses the single-column estimate where the leading field has already changed the page estimate, or where the projection lacks usable pair stats or an equality value falls outside its common list. It continues to apply the original SQL predicates, resource limits, and snapshot guards while running the selected plan.

Set `REDIS_ARROW_PAIR_COST_STATS=0` to use independent selectivity estimates for an existing projection. The `correlated_equality_pairs` field in multiway plan diagnostics reports how many pair equality estimates the planner used.

See the [intent](intent.md) and [verification plan](plan.md).

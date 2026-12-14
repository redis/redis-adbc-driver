# Specification

The guarded snowflake join planner admits pure residual expressions and
checks eligible date arithmetic before probing. In its serial columnar
path, strict integer column comparisons that are top-level conjuncts
can reject a partial selection once both inputs are chosen. Bind only
unambiguous, non-aliased integer columns in typed storage. NULL and
missing values cannot pass a strict comparison. The original complete
residual remains the final check on surviving rows.

`REDIS_ARROW_SNOWFLAKE_EARLY_INTEGER_RESIDUAL=0` restores the earlier
walk. `snowflake_pruned_join_selections` counts rejected partial
selections. One selection can represent multiple complete rows.

[Intent](intent.md) · [Verification plan](plan.md)

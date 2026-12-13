# Deferred exact arm sums

Capture only single-use CTEs under the eligible two-arm FULL JOIN and ordered prefix limit. Complete and validate each native grouped reduction before exposing its groups. The pair builder uses the grouped keys while preserving NULL padding and stable duplicate matches.

Compute each requested arm partition independently using its existing order, NULL placement and exact widened coefficient arithmetic. Cache results by the arm's original group ordinals so duplicate matches can reuse them. If the outer consumer declines, finish the whole relation from the captured groups. Native execution errors are returned before the parent applies LIMIT.

`REDIS_ORDERED_PREFIX_ARM_SUMS=0` restores eager arm sums. `ordered_prefix_arm_sum_rows` counts groups evaluated in the selective consumer.

[Intent](intent.md) · [Verification plan](plan.md)

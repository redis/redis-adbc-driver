# Positional FULL JOIN rows

Recognize a two-way FULL JOIN of held positional sources under the ordered prefix window. Require one or two direct cross-arm equality keys with matching signed-integer or Date32 types, no residual predicates, and direct projections or a CASE that chooses between the two sides of one matched key. Preserve projected value types, NULL extension, duplicate matches and their stable order.

Complete both input arms before joining. Validate physical row values, pair counts and cancellation before the ordered window reads compact pair ordinals. Use the ordinary plan when the proof fails or fanout exceeds the view's budget. Report `ordered_prefix_full_join_rows` when the window uses the view. `REDIS_ORDERED_PREFIX_FULL_JOIN=0` switches back to the materialized input.

[Intent](intent.md) · [Verification plan](plan.md)

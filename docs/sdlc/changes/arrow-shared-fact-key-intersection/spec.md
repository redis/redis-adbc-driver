# Shared fact key intersections

For an eligible streamed inner join, prepare two small, independent
dimensions first if both use the same single integer fact key. Compare the
existing exact key buckets of the prepared inputs. A disjoint set proves no
fact row can match both, so the driver returns an empty join after validating
its snapshot pin. If the buckets overlap, continue the same join with the
same rows and duplicate chains.

Only published managed snapshots and already materialized in-memory inputs
qualify. The driver requires predicates that are safe to evaluate in any
order, and preserves the existing path for NULL-extending dimensions,
dependencies between the selected inputs, fact-first plans, and non-integer
keys. The emptiness check requires both exact bucket maps to stay in memory.

Set `REDIS_ARROW_JOIN_FACT_KEY_INTERSECTION=0` to disable the proof.
The `streamed_join_empty_fact_keys` receipt counts proven empty joins.

See the [intent](intent.md) and [verification plan](plan.md).

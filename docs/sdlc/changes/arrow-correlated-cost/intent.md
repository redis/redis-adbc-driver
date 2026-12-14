# Correlated Arrow join estimates

Albert Wong requested this change on 2026-12-12. The implementation starts from driver commit `ec4faf80`.

The projected join cost model estimates each equality separately. A SQL predicate on both region and nation can therefore underestimate matching rows when the nation determines the region. The build cost model also treats a composite key as if it had only its first field.

Use bounded joint frequencies and distinct counts from managed projections to price join orders. This follows PostgreSQL's use of multivariate statistics for correlated predicates. [PostgreSQL planner statistics](https://www.postgresql.org/docs/18/planner-stats.html)

See the [specification](spec.md) and [verification plan](plan.md).

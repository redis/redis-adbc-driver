# Terra Flex failure replay

The December 28–30 Terra Flex reset run recorded failures beyond the regressions verified in [PR #1259](https://github.com/redis/redis-adbc-driver/pull/1259). Use the [original validation record](../terra-flex-reset-fixtures/validation.md) to identify cases for targeted replay from the merged revision `f8e1ab21`.

The requested outcome is to fix reproducible driver or fixture failures on the disposable Terra Flex cluster and record the new outcomes. Use the same correctness assertions for standalone Redis and Cluster API Redis.

[Specification](spec.md) · [Plan](plan.md) · [Validation](validation.md)

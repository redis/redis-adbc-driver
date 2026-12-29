# Recover private managed index capacity on Flex

Baseline `50d4ed00` · Requested by Albert Wong

At the Search disk-index cap, `CREATE TABLE` can fail on Flex even when
retired driver indexes are available for reclamation. The same statement
succeeds on RAM. The driver should recover available capacity during managed
snapshot index creation while preserving the existing ownership rules.

See the [specification](spec.md), [plan](plan.md), and
[GitHub issue #862](https://github.com/redis/redis-adbc-driver/issues/862).

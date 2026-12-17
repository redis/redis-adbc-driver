# Restore the Test and release checks after backend discovery

2026-12-17 · Base commit `37b0551d` · Requested by the repository user

Since [#1195](https://github.com/redis/redis-adbc-driver/pull/1195) made
`adbc.redis.backend=auto` the default, every pull-request
[Test run](https://github.com/redis/redis-adbc-driver/actions/runs/50125440302),
the macOS [release test](https://github.com/redis/redis-adbc-driver/actions/runs/50125440587)
and the [Flex REDIS_URI suite](https://github.com/redis/redis-adbc-driver/actions/runs/50125440362)
fail their ACL tests: users with exactly the documented rules log a
`command|info` denial. Separately, since 2026-12-14 the nightly
[Cluster API shards](https://github.com/redis/redis-adbc-driver/actions/runs/50019560905)
fail two atomic snapshot point-read tests.

Keep the go-redis fallback for a refused discovery. Do not weaken the
no-denial assertions or list either test as a known failure.

[Specification](spec.md) · [Plan and verification](plan.md)

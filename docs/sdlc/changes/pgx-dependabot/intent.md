# Resolve the benchmark's pgx Dependabot alerts

Recorded 2026-12-16 against `4dbdb903`. Requested by the repository user and implemented by Codex. See the [specification](spec.md) and [verification](plan.md).

Dependabot flags pgx v5.7.6 in the direct-copy Arrow benchmark. Upgrade the benchmark module so developers can use its PostgreSQL client with the fixes for all three open alerts. [Alert 2](https://github.com/redis/redis-adbc-driver/security/dependabot/2), [alert 3](https://github.com/redis/redis-adbc-driver/security/dependabot/3), [alert 4](https://github.com/redis/redis-adbc-driver/security/dependabot/4).

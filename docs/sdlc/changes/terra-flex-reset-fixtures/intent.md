# Terra Flex reset fixtures

The Redis ADBC reset tests used single-node inspection and installed cluster ACL users only on primaries. On the disposable Terra Flex target, inspection hit slot redirects, Search indexes survived resets, and bootstrap authentication failed when it reached a replica.

The reset run used a revision where `PrepareForeignIndexRefresh` could create a managed operation on Terra Flex while `RefreshForeignIndexes` refused that mode. Current `main` supports direct managed refresh on Flex. This change carries that support through the retained prepare path and repairs fixture routing, fault injection, and timeout coverage. [GitHub #1258](https://github.com/redis/redis-adbc-driver/issues/1258)

[Specification](spec.md) · [Plan](plan.md)

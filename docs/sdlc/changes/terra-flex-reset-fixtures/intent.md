# Terra Flex reset fixtures

The Redis ADBC reset tests used single-node inspection and installed cluster ACL users only on primaries. On the disposable Terra Flex target, inspection hit slot redirects, Search indexes survived resets, and bootstrap authentication failed when it reached a replica.

This change covers the test fixtures and their validation. Driver behavior and provider failover orchestration are outside its scope.

[Specification](spec.md) · [Plan](plan.md)

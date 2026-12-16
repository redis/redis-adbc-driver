# Schema default CI follow-up specification

See [intent](intent.md) and [plan](plan.md).

CLI tests without schema overrides must expect `redis_managed` for managed
copy/adopt, including metadata queries. ACL tests whose SQL harness and grants
intentionally use `public` must explicitly select that schema for helper imports.
The NaN legacy-copy test must import into its harness schema. Keep all assertions
and ACL permissions intact; no production changes or broader skip conditions.

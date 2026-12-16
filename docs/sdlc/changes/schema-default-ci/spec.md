# Schema default CI follow-up specification

See [intent](intent.md) and [plan](plan.md).

CLI tests without schema overrides must expect `redis_managed` for managed
copy/adopt, including metadata queries. ACL tests whose SQL harness and grants
intentionally use `public` must explicitly select that schema for helper imports.
The NaN legacy-copy and snapshot import tests must import into their harness
schema. Shared unmanaged options used for registration, ingestion, cancellation
and replacement must select the same schema as the SQL harness. Keep all assertions
and ACL permissions intact; no production changes or broader skip conditions.

Snapshot metadata comparisons must tolerate concurrent schema completion order
while checking all field values and Arrow types. Keep column and table payloads
intact; do not filter out the new built-in schemas or serialize production reads.

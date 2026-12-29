# Wide managed SQL rewrites on Flex

Baseline `285f2e1f` (merged #1237) · Requested by Albert Wong

CREATE TABLE AS, ALTER TABLE, CREATE INDEX, and materialized-view creation
and refresh can write wide rows. A row that fits within the RAM driver's
64 MiB packet budget can exceed the Flex driver's 24 MiB function budget.
Give these SQL statements the same behavior across both backends.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
The native Redis Function limit is tracked in
[MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441).

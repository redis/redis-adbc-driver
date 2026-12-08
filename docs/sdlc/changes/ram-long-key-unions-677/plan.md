# Plan

See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Wait for [#900](https://github.com/redis/redis-adbc-driver/pull/900)'s
   mirrors; prototype on its branch head, then rebase onto `main` once it
   merged.
2. Prototype `keyUnionLimit` and `longKeyUnionQuery` for literal lists,
   `IN` subqueries and row `IN` terms, with a placeholder limit (one key per
   row image, at most 131,072).
3. Provision a dedicated EC2 host with Redis Software RAM and 4x QPF, load
   `orders` (1,000,000 rows) and `orders_s` (100,000), and time raw Search
   unions and the driver's lists up to 131,072 keys (OLTP only).
4. The prototype's lists cost time quadratic in their length before any
   Redis command: profile, and fix `checkRecords` (with a unit test that fails
   before the fix).
5. Choose the limit from the measurements: 8 row images per key. Time the
   non-unique `cust` column: 65,536 keys exceeded the complete candidate
   read and ran for minutes in row-ID windows. Time other query shapes
   (aggregates, top-k, ordering): partitioned reads grow with the square of
   the list. Cap the union at 16,384 keys and count candidates at planning
   (`longUnionFits`) rather than switching reads at run time.
6. Unit tests for the cap choice and the count's skips; an integration test
   for long lists, with a lowered result cap for the count; update
   `TestSQLRowValueScale`. `gofmt`, `go vet` and the unit pass.
7. Final ABBA runs of `main` and the change at 1,000, 2,000, 4,000 and
   10,000 keys on both tables, then the other shapes and Search counts.
8. Run the Software suite (CI's 4 snapshot and 3 ordinary shards) on the
   same host after the timings; copy the results, terminate the host.
9. Update `docs/driver-reference.md` and `docs/redis-flex.md`, and record the
   validation and the benchmark README.

# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

Files:
- `go/join_snowflake.go`: `snowflakeParallelPredicate` calls the new
  `snowflakeParallelCheck`.
- `go/join_snowflake_predicate_test.go` (new): the check against the walked
  check, and its cost on a 20,000-key demand.
- `go/join_fact_prefetch.go` (new): `factPrefetchReady`, `startFactPrefetch`
  and `factPrefetch` (wait, result).
- `go/join_stream.go`: the streamed join sets the demand limits before the
  dimension loop, starts the prefetch in it, waits for it on every exit and
  records `fact_prefetch_after_dimensions`.
- `go/join_stream_parallel.go`: `scanParallelStarFacts` uses the prefetched
  read for an identical query.
- `go/join_star_candidates.go`: `flexReaderPlan` becomes `flexReaderPlanOn`
  for a store, and `scanParallelStarCandidates` records
  `prefetched_candidates`.
- `go/join_fact_prefetch_test.go` (new): readiness and result use, no Redis.
- `go/join_fact_prefetch_integration_test.go` (new): a Q9-shaped snowflake
  through SQL, with Flex.
- `benchmarks/olap-release/diagnostics.py` and its test: keep the two plan
  keys.
- `docs/redis-flex.md`: the streamed join paragraph.

Order:
1. **Profile Q9 on the EC2 Flex fixture** with a main-equivalent build: a
   timeline of the execution diagnostics and the client's cgroup CPU. The
   fact's candidate read waits for the dimension reads (see
   [intent](intent.md)).
2. **Write the readiness and result tests**, then the prefetch, and the SQL
   test.
3. **Measure Q9** with the harness's single-query protocol, main against the
   prefetch, in ABBA order. Check whether the last pass's timeout reproduces:
   a Q1–Q9 pass on main, and the pass's own driver against main.
4. **Profile the prefetch build's CPU.** About 12 % of it walked the key
   demand's expression tree; find the quadratic parallel-predicate check,
   time it, and write its equivalence and cost tests (both fail first), then
   the linear check.
5. **Measure main, main with the check only, and both changes**, in
   ABCCBA order, then main against the final commit in ABBA order.
6. **Run the checks:**
   - the unit-only pass, `gofmt`, `go vet` and the harness's diagnostics
     tests;
   - the new tests and the Flex, star-join, snowflake and join suites,
     including `-race`, on a disposable Flex test database on the fixture's
     cluster (never the TPC-H database, and not while timing). Confirm the
     SQL test fails with the prefetch disabled.
7. **Record what #679 could still win**: CPU and allocation from the
   profiles.

Not done here:
- **#679's row representation.** The dimension phase is round-trip bound, so
  the storage change is not part of this change (see
  [validation](validation.md#679)).
- **Other walks of the demand.** About 1.6 s of CPU still walks expression
  trees in the final profile, spread over the parallel workers.
- **Prefetching more than the fact.** A dimension's own reads are unchanged,
  and stars without a snowflake branch keep their order.
- **Semi-join and ACL tests on a Flex database.** Nine fail there with main
  as well (see [validation](validation.md#tests)).
- **Starting earlier than the first dimension.** The first dimension prepared
  supplies Q9's demand; its 200,000-row read took about 1.5 s.

# Implementation plan

1. Add bounded module commands for managed projections and complete
   application-owned HASH reads, and extend the Software fixture setup.
2. Route SQL payload reads through the existing direct RESP3 connection pool.
   Retain existing visibility, residual filters, and SQL execution.
3. Compare native and module-backed SQL results on a disposable module-enabled
   Redis Software fixture. Check key order, binary values, empty values,
   NULLs, updated and deleted rows, and source HASH ownership.
4. Use three independently bootstrapped EC2 hosts. Record and validate
   module page use per execution, collect suite outcomes, and terminate
   owned resources.

## Direct backend and scan performance

1. Route catalog operations, search, snapshot transactions, and writes through
   direct RESP3 on Arrow connections. Keep module-backed scans eligible under
   the same visibility and planning checks.
2. Pipeline bounded HASH scan command groups and feed eligible managed
   projections and scalar reductions from decoded IPC columns.
3. Verify all three table modes on module-enabled Redis Software and verify
   native SQL on a separate module-free Redis Software database. Check the
   pipeline wire behavior and measure IPC input processing separately from
   end-to-end suite latency.
4. Record the selected backend and scan counters in future OLAP runs. The
   focused implementation checks do not replace the SF 0.1 AWS suites.

See [intent](intent.md) and [specification](spec.md).

## Benchmark query coverage

- Verify key-demand bounds and exact residual joins with the star-join tests.
- Test CTE branch filters with distinct output aliases and compare with
  pushdown disabled.
- Compare fixed-point scalar and grouped results with compute disabled on
  Redis Software at verified 4× QPF. Confirm positive command counters.
- Run TPC-H, TPC-DS and SSB at SF 0.1 on separate EC2 hosts and capture
  per-query coverage, complete fetch timings and DuckDB validation.

## Grouped compute and shared scans

December 10, 2026. Requestor Albert Wong. Author Codex. Base commit `552ca9c9`.

- Try bounded grouped Arrow aggregation before partitioning the same input in
  the driver. Preserve the partition and spill path after a budget refusal.
- Extend lazy scalar aggregate cohorts to pinned RAM sources when enough
  compatible siblings can share one directory scan. Keep CASE result
  finalization and lane errors lazy.
- Verify the SF 0.1 TPC-H Q1 and TPC-DS Q9 SQL, including output values,
  grouped response counters and the number of shared source scans.

## Grouped aggregation and cohort performance

- Negotiate bulk aggregate support and keep grouped module output exact.
- Batch pinned Arrow cohort directory reads and sends across eight IPC pages.
- Check results against DuckDB and compare native, Arrow scans, and grouped
  Arrow compute for the affected queries on the same loaded AWS hosts.

## Star and snowflake pushdown

- Negotiate the module 0.9 filter command and use existing snapshot sources.
- Build exact key sets for selective joins and supply unique prepared
  dimensions to eligible grouped fact probes.
- Validate NULLs, unmatched keys, group states, and fixed-width arithmetic.
- Run all three benchmarks at SF 0.1 and compare operation counters and
  timings against the native baseline and Arrow 0.8.

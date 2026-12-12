# One-request Arrow segment aggregates

Drafted 2026-12-12 for Albert Wong against driver main at `d6730974`
and module main at `24a8461`.

The [SF 0.1 comparison](../../../../benchmarks/olap-release/results/postgresql-inspired-sf01-ec2-2026-12-12/README.md)
shows that Redis already benefits from sparse probe indexes, memoization,
and parallel reductions. TPC-H Q13 still sends about 30 MB of Arrow IPC to the
driver. TPC-DS Q64 and Q72 also spend substantial time outside the new module
join paths.

Ranked opportunities from that evidence and the current code:

1. Execute selective outer joins and their reductions on the shard. Use Q13
   to test pushing build-side ON predicates below a LEFT hash join while
   preserving null extension. Measure IPC bytes and full-fetch latency.
2. Choose access paths and join order using better cardinality estimates.
   Collect joint frequencies and distinct counts for correlated projected
   keys to choose between sparse probes, scans, and join orders. Use Q64 and
   Q72 to identify which execution paths still need broader operator coverage.
3. Reduce wait time between driver and shard. For the first change, send small
   fact-only reductions as a single request. For multi-batch reads, evaluate
   pipelining independent requests with bounded outstanding result bytes.
4. Reuse expensive join state across repeated executions when the input
   snapshot and predicate bindings match. Measure cold and warm runs separately
   and account for retained memory per shard.
5. Profile ingestion as a separate workload. Batch projection construction
   and index work before publishing the managed table, using PostgreSQL COPY
   and post-load index creation as the model.

See [specification](spec.md) and [implementation and validation](plan.md).

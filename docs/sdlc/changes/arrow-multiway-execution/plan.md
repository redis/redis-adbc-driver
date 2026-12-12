# Arrow OLAP join implementation and verification

Status as of 2026-12-12. Working-tree implementation.

1. Bind and cost projected joins in the driver. Execute bounded builds
   and dependent probes in the Arrow module.
2. Add sparse page pruning, early membership intersection, and typed
   serial probes for transient join consumers.
3. Implement count preaggregation and group-filter reuse under the
   original snapshot pin.
4. Verify the module, planner, and SQL results, then compare targeted
   SF 0.1 queries with their corresponding fast paths disabled.

See the [intent](intent.md) and [specification](spec.md).

The local SF 0.1 comparison matched DuckDB on all five targeted queries.
The corresponding fast path cut TPC-H Q3 from 1.79 s to 79 ms, Q13 from
2.60 s to 2.33 s, Q18 from 1.55 s to 60 ms, TPC-DS Q42 from 8.92 ms to
6.08 ms, and SSB Q2.2 from 409 ms to 52 ms. Focused integration on
Redis Software at 4× QPF verified composite LEFT joins, weighted counts,
grouped membership reuse, and the serial columnar probe. The full EC2
suite comparison remains outstanding for this change.

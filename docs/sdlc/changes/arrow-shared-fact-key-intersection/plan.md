# Shared fact key verification

- Compare two already-prepared integer dimensions by their exact join
  buckets, reusing the existing builder and streaming result path.
- Test SQL with two nonempty filtered inputs whose keys are disjoint, plus
  an overlapping variant with duplicates and NULL keys.
- Verify that a predicate which can raise a SQL error retains its original
  behavior when the proof is enabled.
- Compare the optimization gate on and off on the same dedicated Redis
  Software fixture and check the execution receipt.

The exact bucket test, SQL parity and error tests, and managed snowflake
regressions passed on Redis Software 8.8 with verified 4× QPF. The disjoint
case produced the receipt once, and the overlapping case preserved duplicate
matches. Both gate settings reported the same division-by-zero error in the
case with an effectful predicate.

See the [intent](intent.md) and [specification](spec.md).

[Dedicated EC2 comparison and query-level samples](../../../../benchmarks/olap-release/results/postgresql-inspired-join-cost-sf01-ec2-2026-12-12/README.md)

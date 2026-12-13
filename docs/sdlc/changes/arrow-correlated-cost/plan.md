# Implementation and verification

- Publish bounded pair frequencies with immutable projected pages and verify that they survive metadata serialization.
- Reuse a pair for distinct equality predicates on the same projected table or for a composite build key. Use old estimates when the pair is unavailable or disabled.
- Verify that a pair changes the expected join order when the independent estimates misprice two highly correlated predicates. Cover matching tuples, missing tuples, NULLs, reverse predicate order, leading-page ranges, older projections and bounded collection.
- Compare SQL results and plan diagnostics with pair costing off and on in a fresh projected fixture on Redis Software with verified 4× QPF.

## Local results

The planner test changed the synthetic join order from fact → geography → other to fact → other → geography after applying the joint estimate. The same SQL returned `example|10` with pair costing disabled and enabled on Redis Software 8.8 with verified 4× QPF. Its query plans reported zero and one applied pair estimates, respectively.

See the [intent](intent.md) and [specification](spec.md).

[Dedicated EC2 comparison and query-level samples](../../../../benchmarks/olap-release/results/postgresql-inspired-join-cost-sf01-ec2-2026-12-12/README.md)

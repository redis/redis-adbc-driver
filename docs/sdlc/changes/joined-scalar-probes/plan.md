# Implementation and verification

- Bind indexed correlation columns to their stored join inputs and reuse scalar grouping and result caching.
- Compare the optimized query with the original execution on Redis Software with verified active 4× QPF. The regression covers equal decimal minima, nonmatching regions, NULL costs, and absent groups. Verify one grouped probe serves the outer keys.
- Compare the original and optimized TPC-H Q2 on dedicated Arm64 EC2 at scale factor 0.1 with identical SQL, projections, and full-result validation.

[Intent](intent.md) · [Specification](spec.md)

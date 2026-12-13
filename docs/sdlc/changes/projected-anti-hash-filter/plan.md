# Verification plan

- Run signed membership and missing value checks for the module filter.
- In Redis Software, compare the same anti-join query with the gate on
  and off and validate its NULL and out-of-range rows.
- Keep an erroring earlier residual visible on a row the bitmap would omit.
- Compare full fetches and execution receipts for the synthetic workload
  and TPC-H Q22 in the dedicated EC2 run.

[Intent](intent.md) · [Specification](spec.md)

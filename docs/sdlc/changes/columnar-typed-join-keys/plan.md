# Verification plan

- Compare key order and matches for duplicate composite keys, signed
  and zero values, NULLs, absent columns and unmatched LEFT JOIN rows.
- Compare the same SQL totals and lookup receipts with each gate
  on Redis Software with the Arrow module and verified 4× QPF.
- Benchmark the same-binary gate on an isolated probe and on canonical
  TPC-DS Q72 on dedicated EC2.

[Intent](intent.md) · [Specification](spec.md)

# Verification plan

- Compare INNER and LEFT join values and order with the original path
  for negative dense ranges, extreme disjoint ranges, duplicates and NULLs.
- Verify each SQL gate using independent count and sum checksums.
- Time sparse, dense and disjoint controls on dedicated EC2. Record
  eligible execution receipts and whether canonical queries use them.

[Intent](intent.md) · [Specification](spec.md)

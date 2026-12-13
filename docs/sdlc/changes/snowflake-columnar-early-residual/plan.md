# Verification plan

- Verify both gates return the same ordered results with a strict signed
  comparison, duplicates, equality at the boundary and NULLs.
- Verify that repeated column names keep complete-row evaluation.
- Compare exact SQL aggregates and pruning receipts on Redis Software.
- Compare the same-binary gate on canonical Q72 on dedicated EC2.

[Intent](intent.md) · [Specification](spec.md)

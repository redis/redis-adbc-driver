# Verification plan

- Compare the optimized and original output, including row order, on
  integer/DATE keys with duplicates, NULLs, and a residual predicate.
- Validate gated SQL against independent count and sum checksums.
- Compare gate settings on the same dedicated EC2 candidate. Record
  standalone control results and applicability to canonical TPC-DS Q51.

[Intent](intent.md) · [Specification](spec.md)

# Intent

2026-12-24. Requested after a local security review of checkout `a0b53b1c`.

Reject deeply nested SQL before the parser exhausts the host stack. Reject
oversized parameter positions before parameter schema discovery allocates
metadata. Preserve ordinary SQL and parameter numbering, and keep the existing
working-tree changes intact.

[Specification](spec.md) · [Plan and verification](plan.md)

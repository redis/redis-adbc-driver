# Reduce conditional shares in projected joins

Albert Wong requested this performance change on 2026-12-13. The driver baseline is `34701123`.

TPC-H Q8 has eight input tables and two SUM expressions, one conditional. The full scale factor 0.1 baseline fetched intermediate facts and measured 339.53 ms on Redis versus 34.27 ms on PostgreSQL. The existing projected join supports six stored inputs.

Prove that two small dimension leaves can be replaced by exact predicates, then reduce the six retained inputs before returning yearly subtotals.

[Specification](spec.md) · [Verification plan](plan.md)

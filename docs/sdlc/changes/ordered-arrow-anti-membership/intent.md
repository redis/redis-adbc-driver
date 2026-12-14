# Intent

The canonical TPC-H Q22 derived customer scan requests physical row-ID
order. The existing exact anti-membership filter declines sorted
requests, even when the selected snapshot source already yields that
order. Allow the filter on this narrow scan shape to reduce HASH row
transfer while preserving discovery order and SQL residual evaluation.

Requested Dec 12, 2026. Driver baseline `64c40c25`. Status in review.

[Specification](spec.md) · [Verification plan](plan.md)

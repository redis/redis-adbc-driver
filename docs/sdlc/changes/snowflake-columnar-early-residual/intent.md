# Intent

Q72's columnar snowflake join currently assembles complete output rows
before checking pure integer residuals. Reject failed selections as soon
as both typed operands are available. Preserve SQL results, output order
and fallback behavior.

Requested December 12, 2026. Driver baseline `3515b34b`. Status in review.

[Specification](spec.md) · [Verification plan](plan.md)

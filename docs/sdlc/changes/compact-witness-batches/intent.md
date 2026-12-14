# Intent

TPC-H Q21 already requests grouped witnesses instead of broad matching
rows. Reduce the remaining driver work spent in receiving each reply,
checking membership in requested keys, and sizing the request pipeline.

Requested Dec 12, 2026. Driver baseline `3515b34b`. Status in review.

[Specification](spec.md) · [Verification plan](plan.md)

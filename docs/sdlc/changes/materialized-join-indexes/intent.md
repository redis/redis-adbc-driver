# Intent

The prior release added typed keys and a compact match chain for
materialized FULL joins. Reuse the proof on eligible INNER and LEFT
joins. Use a direct array for a bounded integer key range and skip
the build index when exact left and right bounds cannot overlap.

Requested Dec 12, 2026. Driver baseline `64c40c25`. Status in review.

[Specification](spec.md) · [Verification plan](plan.md)

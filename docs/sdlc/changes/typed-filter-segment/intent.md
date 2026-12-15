# Typed filters and segment projection

Requested December 15, 2026. Extend existing HASH filters to mixed typed output
and return covered immutable segment columns without revisiting row HASHes.
Preserve SQL semantics, snapshot visibility, ACL checks and bounded ownership.
Rerun the unchanged matched 100K × 105-column benchmark on dedicated Software
4x QPF hosts; report eligibility honestly. Prior PRs #1161 and module #98 are
merged, so implementation belongs in linked follow-up PRs.

See [spec](spec.md) and [plan](plan.md).

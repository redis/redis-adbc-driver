# Constrain snowflake children to proven foreign-key bounds

The measured Q72 used repeated scans of the full date dimension. Immutable
catalog and inventory projections already record the range of date keys they
can join. Use that proof before each child scan to reduce its candidate rows.

[Specification](spec.md) · [Verification plan](plan.md)

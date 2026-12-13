# Positional FULL JOIN input for ordered prefix windows

2026-12-13. Draft follow-up to [driver PR #998](https://github.com/redis/redis-adbc-driver/pull/998).

Q51's ordered limit stops its outer prefix windows early, but the driver's FULL JOIN still builds maps and projected value slices for every joined row. Read the completed join arms by ordinal so the window can use the same values without allocating projected rows.

[Specification](spec.md) · [Verification plan](plan.md)

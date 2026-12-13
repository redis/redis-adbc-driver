# Projected LEFT join histogram

- Recognize an outer grouped `COUNT(*)` over the count produced by the existing eligible LEFT equijoin reduction.
- Read a bounded key bitmap for the complete preserved snapshot. Its popcount must equal the descriptor row count, proving uniqueness and absence of NULL keys. Duplicate and NULL preserved keys use the existing scan and aggregation.
- For an admitted snapshot, histogram the right count associated with each present left key. Missing and all-NULL right groups contribute zero. Right-only keys and holes in the left key domain contribute nothing.
- Keep the ordinary outer SELECT, HAVING, ordering, and limits. Set `REDIS_ARROW_PROJECTED_LEFT_HISTOGRAM=0` for the prior path.

[Intent](intent.md) · [Verification plan](plan.md)

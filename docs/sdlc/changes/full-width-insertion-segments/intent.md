# Full-width insertion-ordered typed segments

Requested by the user on 2026-12-15; implementation in progress. Follow-up to
[typed output](../typed-filter-segment/intent.md).

Serve the complete 100K × 105-column scan from immutable typed segments, including
timestamps, while preserving managed-table insertion order. Select automatically
in fastest, retain exact HASH fallback, and rerun the matched PostgreSQL benchmark
on two dedicated EC2 instances. Update PRs with validated evidence.

See [spec](spec.md) and [plan](plan.md). No release or human approval is implied.

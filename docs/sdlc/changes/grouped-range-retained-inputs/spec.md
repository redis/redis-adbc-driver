# Native retained groups for range counts

Admit the existing exact range shape with one guarded date comparison and direct item and promotion lookups. Count the retained native join by item, week, quantity, promotion key, sold date and ship date. A terminal returns LEFT JOIN stays in that count, preserving one row for misses and all duplicate matches.

Apply the strict date comparison to the grouped days once the pinned range proves the shift cannot fail. Read item labels through a bounded exact unique-key lookup. Count the promotion input by key, including all duplicates. Missing, NULL and unmatched promotion keys extend once. Reject shapes, source proofs or row counts outside the existing bounds and use the previous range plan.

`REDIS_ARROW_SEGMENT_RANGE_RETAINED_GROUPS=0` disables this path. The previous projected LEFT pair count has its own gate and remains available.

[Intent](intent.md) · [Verification plan](plan.md)

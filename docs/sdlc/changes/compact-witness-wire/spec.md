# Specification

Use the optional `ARROW.SEGMENT.KEYWITNESS.V2` command discovered on the
same direct connection. Keep its discovery slot independent of the optional
text-disjunction join, prefix-aggregation and range-count commands, including when any
capability is absent. Encode the first signed key as ZigZag and subsequent
ordered keys as positive unsigned deltas. Validate each reply's member,
absolute request ordinal, ZigZag minimum and unsigned span. Require canonical
varints, strict member and ordinal order, and a representable maximum.

The pinned manifest, page selection, sibling matching, request budget and
post-read pin check apply to both encodings. Publish witness sets only after
all batches validate. A refusal retries the existing command when available.
The existing relational evaluator handles cases where both paths decline.
`REDIS_ARROW_COMPACT_KEY_WITNESS=0` selects the established wire format.
Diagnostics count compact replies and the existing request and reply bytes.

[Intent](intent.md) · [Verification plan](plan.md)

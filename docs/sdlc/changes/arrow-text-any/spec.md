# Specification

Use V7 `ARROW.SEGMENT.TABLEJOIN.PLAN.V7` only after independent command discovery and when the new `text_any` payload is needed. Existing V1–V6 payloads and the same-column IN path retain their existing behavior. `REDIS_ARROW_SEGMENT_JOIN_TEXT_ANY=0` retains client fallback.

`text_any` is an AND of OR groups. First driver scope is multiway aggregate joins (three to six relations): OR trees containing at most 16 non-NULL string-literal equality leaves, each on one INNER relation; literals are bounded to 128 bytes. The combined ordinary-text/grouped-text leaf count remains at most 16, and total field admission stays bounded to 32. Mixed relation OR, LEFT relation filters, unsupported operators/types, nonliteral values and oversized trees retain ordinary execution. WHERE accepts a group when at least one exact leaf is true, including when another leaf has NULL input.

The explicit TPC-DS benchmark profile gains required Q7/Q96 fields. This is fixture configuration, not automatic discovery or publication of arbitrary future query columns. Measure original/corrected profiles with unchanged baseline binaries before attributing V7 gains. Original SQL remains unchanged.

[Intent](intent.md) · [Plan](plan.md).

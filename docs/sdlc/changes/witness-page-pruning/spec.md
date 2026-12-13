# Projected witness pruning specification

Validate every page and the total row count for the pinned projection before
using integer key bounds. Search the sorted requested keys against the
inclusive bounds. An all-NULL primary key page or a disjoint page contributes
no witness. Missing secondary bounds keep all requested keys on that page.
Send the ordered union of possible keys per module request and require each
reply record's key to belong to that request. Install results only after
validating the snapshot pin again and successfully reading all selected pages.
If no page is selected, use the original command path to preserve command
authorization and fallback behavior.

`REDIS_ARROW_SEGMENT_KEY_WITNESS_PRUNING=0` restores the full projection scan
and full requested key list. Receipts report `segment_semijoin_witness_pages_pruned`
and `segment_semijoin_witness_request_key_bytes` for completed witness reads.

See [intent](intent.md) and [verification plan](plan.md).

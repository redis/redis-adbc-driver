# Shared native join dispatch

Keep the compact DISTINCT capture and compact item HAVING capture as separate
conditional branches before ordinary aggregate materialization. Retain the
subsequently merged compact full join capture alongside them. DISTINCT
continues to validate its captured plan in `run`; HAVING retains its plan,
key/date type and aggregate shape checks. Neither consumer should be removed
by the merge. Unsupported inputs retain their existing fallback behavior.

[Intent](intent.md) · [Plan and evidence](plan.md)

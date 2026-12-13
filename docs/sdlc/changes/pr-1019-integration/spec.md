# Specification

Preserve group-key-only joins, disjoint derived branches and V8 anti-join
preparation while threading optional compact count and native witness state
through every table-join caller. A V8 anti-join program must not be sent to
V7 witness preparation; retain the existing fallback instead.

Native witness binding requires a correlated comparison, whereas grouped
EXISTS uses membership binding. Both row maps and compact groups use the
count/value callback reader. Optional command discovery retains independent
V7 witness/text, prefix, range count, compact witness and V8 anti-join flags,
including truncated COMMAND INFO replies.

[Intent](intent.md) · [Plan and validation](plan.md)

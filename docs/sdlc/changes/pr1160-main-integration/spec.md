# Capability contract

Date: 2026-12-15. Source: PR `3393ac1d` and main `100bbd65`. Status: implemented.
[Intent](intent.md) · [Plan and evidence](plan.md)

Keep every existing optional COMMAND INFO position. Typed HASH stays at index
36 and exact DISTINCT at 37. Wide HASH, typed insert, conditional typed insert
and segment Top-K retain indexes 38–41. Grouped membership retains index 42;
append composite counts at index 43 of 44 commands.
Enable each capability only from its own non-nil reply and existing prerequisites.
Missing or truncated replies must leave unavailable capabilities disabled.
Composite counts still require the projection capability.

The name-based hook must exercise all eight tail capabilities independently and
truncation before and after each tail position, plus projection prerequisites.
Historical benchmark artifacts retain their original source and settings.

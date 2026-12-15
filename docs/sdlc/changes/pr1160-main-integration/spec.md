# Capability contract

Date: 2026-12-15. Source: PR `3393ac1d` and main `947d110c`. Status: implemented.
[Intent](intent.md) · [Plan and evidence](plan.md)

Keep every existing optional COMMAND INFO position. Typed HASH stays at index
36 and exact DISTINCT at 37. Wide HASH, typed insert, conditional typed insert
and segment Top-K retain indexes 38–41; append composite counts at 42 of 43 commands.
Enable each capability only from its own non-nil reply and existing prerequisites.
Missing or truncated replies must leave unavailable capabilities disabled.
Composite counts still require the projection capability.

The name-based hook must exercise all seven tail capabilities independently and
truncation before and after each tail position, plus projection prerequisites.
Historical benchmark artifacts retain their original source and settings.

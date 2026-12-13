# Specification

Admit a bounded pinned projection on a single-key inner leaf. Require
bytewise equality on a non-fixed text column and a literal with no pattern
metacharacters. Accept adjacent inclusive integer bounds on the join key.
Refuse shapes that retain any other column from the leaf.

Use the existing `ARROW.SEGMENT.GROUPCOUNT` command to read matching signed
keys and counts. The driver reapplies the integer bounds, preserves duplicate
keys, and synthesizes the exact text value when the consumer needs it. The
same build receives those rows under its existing caps. Unproved predicates,
missing projections, and unsupported plans keep the established read path.
`REDIS_ARROW_SNOWFLAKE_KEY_COUNTS=0` selects that path explicitly.

The Q72 physical profile can supply
`public.customer_demographics:cd_demo_sk,cd_marital_status` and
`public.household_demographics:hd_demo_sk,hd_buy_potential`. Record the same
projections in the baseline and candidate when measuring the execution gate.

[Intent](intent.md) · [Verification plan](plan.md)

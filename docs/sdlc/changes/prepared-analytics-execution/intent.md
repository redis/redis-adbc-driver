# Intent

Date: 2026-12-13. Baseline driver: `57760e225952096d0e5eeb32fec9c54f4688c297`.
Requestor: Albert Wong. Author: Codex task team. Status: validated.

[Contract](spec.md) · [Plan and evidence](plan.md)

The next PostgreSQL-inspired round targets repeated execution setup left in
partitioned aggregate tuples and prefix-rollup group keys. PostgreSQL prepares
expression and tuple comparison work before consuming rows; this driver still
rebuilds fixed source-column membership for each partition tuple and serializes
wide text/numeric group keys for every input row and rollup level. Eligible
rollups also redispatch the same pure numeric product expressions per row.

Prepare immutable tuple positions once, and use exact bounded interned scalar
IDs for eligible rollup keys, and prepare exact numeric input shapes once.
Preserve every SQL result, first representative,
error, retained budget, admission bound and fallback. Dedicated EC2 original SQL
and independent same-binary controls must distinguish path activation from
measured benefit; retain no-ops and regressions.

Primary implementation inspiration: PostgreSQL's
[executor README](https://github.com/postgres/postgres/blob/master/src/backend/executor/README),
[aggregate initialization](https://github.com/postgres/postgres/blob/master/src/backend/executor/nodeAgg.c),
and [tuple grouping](https://github.com/postgres/postgres/blob/master/src/backend/executor/execGrouping.c).
Dictionary interning is an adaptation, rather than a claim about PostgreSQL's
specific hash-key representation.

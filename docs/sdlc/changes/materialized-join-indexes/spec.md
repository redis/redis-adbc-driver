# Specification

Large materialized INNER and LEFT joins may use the existing direct
integer or DATE key proof. Retained execution, unsupported domains,
expression keys, and small inputs retain the generic hash path. Preserve
original residual evaluation, NULL semantics, and duplicate order.

For one integer key, collect exact bounds during proof. Dense build
ranges with at most twice as many slots as build rows, capped at one
million slots, use a direct array. Disjoint ranges skip build indexing
and preserve unmatched output. Preserve constant-predicate evaluation.

Each optimization has a gate and execution receipt. Disable with
`REDIS_FIXED_WIDTH_MATERIALIZED_JOIN=0`,
`REDIS_DENSE_MATERIALIZED_JOIN=0`, or
`REDIS_DISJOINT_MATERIALIZED_JOIN=0`.

[Intent](intent.md) · [Verification plan](plan.md)

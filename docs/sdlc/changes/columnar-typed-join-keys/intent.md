# Intent

A serial Arrow star or snowflake probe reconstitutes a Go `Value` for
each join key component even when compact storage already holds its
canonical integer. Reuse the raw columns through the existing hash
lookup to reduce per-row CPU in workloads such as TPC-DS Q72.

Requested December 13, 2026. Driver baseline `7a9ce423`.

[Specification](spec.md) · [Verification plan](plan.md)

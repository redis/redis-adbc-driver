# Intent

TPC-DS Q51 materializes two grouped window inputs and full joins them by
item and date. Reduce per-row key encoding and per-key allocations on
fixed-width full joins. Preserve materialized join behavior and row order.

Requested Dec 12, 2026. Driver baseline `9f6f1bb0`. Status in review.

[Specification](spec.md) · [Verification plan](plan.md)

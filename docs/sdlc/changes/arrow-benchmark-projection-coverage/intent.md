# Intent

2026-12-12; baseline driver `9f6f1bb0`; implementation in progress.

Expose the required TPCH promotion type and TPCDS brand/manufacturer fields
in managed benchmark projections so SQL can use eligible server operators.
This changes benchmark fixture configuration, not application SQL or automatic
projection publication. See [spec](spec.md) and [plan](plan.md).

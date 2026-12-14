# Contract

Date: 2026-12-12. Source baseline: `3515b34bf`. Status: implementation.
See [intent](intent.md) and [plan](plan.md).

Estimate at most sixteen same-column literal equality alternatives represented
as an OR tree. Sum recorded exact frequencies once per distinct literal; NULL
alternatives contribute no matching rows. Require every non-NULL alternative to
have an exact frequency, including absent values only when the distribution is
complete. Missing/truncated statistics, mixed columns, unsupported types and
expressions retain the prior estimate. Never use advisory statistics to discard
rows, relax eligibility or change predicates. Keep existing projection/page
bounds and scalar correlated-pair costing; set estimates cannot masquerade as
scalar pair equalities.

`REDIS_ARROW_SET_COST_STATS=0` retains prior costing. The default follows the
existing Arrow optimization convention (enabled for unset or `1`). The parent
`REDIS_ARROW_PLAN_COST` switch still controls cost-based join selection.
Diagnostics record the switch and selected order. Optional module early-probe
counts are accumulated when present and ignored when absent or malformed, with
no change to query execution or compatibility.

Validate bounds, duplicate/NULL alternatives, missing tails and a plan-order
flip. Full-fetch live control results must agree across settings; retain original
workload regressions and distinguish micro/causal controls from suite results.

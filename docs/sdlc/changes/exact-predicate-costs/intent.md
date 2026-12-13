# Intent

Date: 2026-12-13. Baseline: driver `63ae0d12`. Status: implementation.
Requestor: Albert Wong. Author: Codex task subagent.

[Contract](spec.md) · [Plan and validation](plan.md)

The user requested five new PostgreSQL-inspired analytics improvements. This
companion driver change implements three planner opportunities: integer/date
range costs, cross-column OR costs, and correlated literal-set costs. Existing
projection distributions support these estimates but the current multiway join
costing uses only scalar equality and independent same-column set marginals.

Choose better bounded join orders without changing any predicate, eligibility,
row limit, publication contract or result semantics. Actual default and isolated
same-fixture controls must prove order/counter changes and fully fetch exact
results; retain workload regressions and no-op controls.

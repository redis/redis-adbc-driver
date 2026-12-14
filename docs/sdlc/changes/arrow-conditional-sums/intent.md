# Reduce guarded decimal sums within segment joins

Drafted 2026-12-12 for Albert Wong from driver main `9f6f1bb0`.

The measured TPC-H Q14 SQL cannot use the existing segment join reducer. Its
numerator is a decimal expression guarded by `p_type LIKE 'PROMO%'`, whereas
V5 supports equality-based literal integer indicators. The old benchmark
projection also omits `p_type`. Consequently the driver reads projected HASH
rows and computes this join and aggregate locally.

Bind a bounded original conditional SUM into a newly advertised module V6
plan. Preserve the searched CASE's lazy branch evaluation, SQL NULL behavior,
exact numeric arithmetic, duplicates and existing fallback. Do not rewrite
SQL or replace CASE with arithmetic masks. The benchmark's explicit matched
projection correction is described [separately](../arrow-benchmark-projection-coverage/intent.md).

See [specification](spec.md), [implementation plan](plan.md) and
[validation](validation.md).

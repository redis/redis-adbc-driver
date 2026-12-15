# Intent

Date: 2026-12-14. Baseline driver `fe0906590c45c562bccabbfd0db3f20bb339b14c`.
Requestor: Albert Wong. Author: Codex task team. Status: implementation.
[Contract](spec.md) · [Plan](plan.md)

Implement bounded exact native COUNT(DISTINCT) rather than transporting all
source tuples to the driver. Preserve duplicates, NULLs, fixed-point equality,
statement snapshots, errors and fallback. Exact native sets must be unioned
across every partial/page; adding page-local distinct counts is incorrect.
TPC-H 16 is an investigation target, not a promised activation: its existing
anti-join rewrite may bypass the generic native aggregate path.

# Intent

Date: 2026-12-14. Source: `67f227dac831891e436e11922619b5582380d012`.
Status: implemented. Requestor: alberttwong; implementation: Codex.
PR: https://github.com/redis/redis-adbc-driver/pull/1123.

Restore compilation of the guarded Decimal ratio tests, which reference missing
ordering-experiment helpers. Keep the conjunctive and standalone differential
checks runnable on this branch without importing unrelated experiments.

See [spec](spec.md) and [plan and evidence](plan.md).

# Intent

Date: 2026-12-14. Source: `0aa53d534c`. Status: implementation and validation.
Requestor: repository user; author: Codex.

Fix the current Actions failures without removing required checks or broadening
known-failure lists. The latest PR run failed shared-role SELECT validation;
the nightly failed wide unmanaged aggregation on the Software Cluster API.

Evidence: [PR run](https://github.com/redis/redis-adbc-driver/actions/runs/49311341508),
[nightly](https://github.com/redis/redis-adbc-driver/actions/runs/49254963348).
These are test-harness changes; production behavior is outside scope.
See [spec](spec.md) and [plan](plan.md).

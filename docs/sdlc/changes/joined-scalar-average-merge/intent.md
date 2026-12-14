# Intent

Date: 2026-12-13. Requestor: alberttwong. Author: Codex.
Source: PR head `4ed74f75838f78068d767174d5726596a8e56d76`, main
`c3155609100fe9b38ecdbc83200f807d322329ba`.
PR: [#1091](https://github.com/redis/redis-adbc-driver/pull/1091).
Status: merge repair.

## Problem and outcome

PR #1091 conflicts with main in the Arrow scan metrics structure and JSON
export. Merge main while retaining joined scalar average and bounded rank
metrics. Query behavior and historical benchmark claims are outside this repair.

See [spec](spec.md) and [plan](plan.md).

# Specification

Date: 2026-12-13. Requestor: alberttwong. Author: Codex.
Source: PR head `4ed74f75838f78068d767174d5726596a8e56d76`, main
`c3155609100fe9b38ecdbc83200f807d322329ba`.
PR: [#1091](https://github.com/redis/redis-adbc-driver/pull/1091).
Status: implemented.

## Contract and boundaries

Both joined scalar average counters and both bounded rank counters remain
independent atomic fields with their original JSON names. All other main
changes merge unchanged. The existing opt-in average reuse and fallback logic
remain unchanged.

## Acceptance

Resolve all conflict markers, retain both metric groups, format Go, and run
the unit-only suite and vet. No live Redis or benchmark evidence is implied.

See [intent](intent.md) and [plan](plan.md).

# Preserve unmanaged SQL behavior on Flex

2026-12-28 · Baseline `3dc896f8` · Requested by Albert Wong

A small but wide HASH can hit the driver's atomic size-check work budget on
a growing UPDATE. Separately, a point SELECT can hit the driver's 4,095-key
complete membership proof limit after a native INKEYS miss. RAM succeeds
in both cases. Preserve the SQL results and retain the source-ownership,
size, and membership checks.

See the [specification](spec.md), [plan](plan.md), and
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).

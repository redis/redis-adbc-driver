# Preserve unmanaged key predicates on Flex

2026-12-28 · Baseline `2a2aeb6c` · Requested by Albert Wong

A finite `__key IN (...)` query can scan an entire foreign index on Flex
and fail at the 4,095-document membership proof limit after a native
INKEYS miss. A direct `__key = CAST(... AS CHAR)` query can also omit rows
because SQL ignores CHAR padding while physical HASH keys compare bytes.
The same statements return the expected rows on RAM.

See the [specification](spec.md), [plan](plan.md), and existing upstream
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).

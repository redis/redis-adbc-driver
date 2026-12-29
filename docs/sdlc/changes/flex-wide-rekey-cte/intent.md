# Wide managed rekeys and data-modifying CTEs on Flex

Baseline `c4cada3d9` (merged #1238) · Requested by Albert Wong

Managed rekeys and writes inside a data-modifying WITH statement can copy or
write images larger than 24 MiB. These statements should have the same SQL
results and errors as RAM, including an occupied target name and a failure
after a CTE write.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
[MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441) tracks native Lua
argument admission on Flex.

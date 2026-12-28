# Managed SQL above the Flex row-ID precision boundary

2026-12-28 · Baseline `c7e3ee58` · Requested by Albert Wong

Managed `INSERT` refused to allocate a row ID above 2^53 on Flex while RAM
accepted it. Support the same statement and exact signed 64-bit SQL results on
both products. The driver may use different safe access paths.

See the [specification](spec.md) and [plan](plan.md).

# Managed foreign indexes on Redis Software Flex

2026-12-28 · Baseline `ecfcd48b`

Bring managed foreign-index discovery and imports to Flex v2 with Search on
disk. The previous driver accepted unmanaged registrations and refused
managed copies on Flex. Preserve the existing application ownership and
snapshot publication rules.

See the [specification](spec.md), [plan](plan.md), and
[Flex compatibility guide](../../../redis-flex.md).

# Broaden RAM and Flex parity discovery

Baseline `7b7d75da` (merged #1233) · Requested by Albert Wong

Reuse the dialect corpus and generate related Flex probes from one fixture.
Compare baseline and candidate builds with one command and keep actionable
repros for unmanaged queries whose key set comes from SQL.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).

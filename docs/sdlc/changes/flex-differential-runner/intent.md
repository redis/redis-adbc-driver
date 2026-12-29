# Redis RAM and Flex SQL differential testing

2026-12-28 · Baseline `68d77849` · Requested by Albert Wong

Run identical SQL against Redis Software RAM and Flex to detect differences in
observable behavior. Capture each mismatch as a reusable case. Fix differences
in the driver when it can preserve SQL semantics with the capabilities the
backend provides.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).

# Discover the Arrow backend at connection open

2026-12-17 · Base commit `4393f40c` · Requested by the repository user

Applications can use the same ADBC configuration across endpoints with and
without the Arrow module. Preserve explicit backend selection for clients that
require a particular backend and for benchmark controls.

[Specification](spec.md) · [Plan and verification](plan.md)

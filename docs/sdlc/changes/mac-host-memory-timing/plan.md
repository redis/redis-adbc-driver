# Plan

2026-12-02 (base main `299be31f`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Collect the 2026-12-01 timings and the host samples from the local fixture's probe logs and the session's measurements, keeping each run's time, VM size and host state.
2. Write this record and the [validation](validation.md) table.
3. Add the host-memory check to the [harness README](../../../../benchmarks/olap-release/README.md#host-memory-on-macos).
4. Check every link and number against the source logs.

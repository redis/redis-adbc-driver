# Configurable source insert batching

The [two-host Software 4× QPF study](results/2026-12-15/README.md) records the
128..8192 ceiling sweep, selected automatic default, complete exact validation,
neighbor GET latency, final automatic confirmation, source manifests and cleanup.

`run.py --root <private-root> --phase sweep --host A --confirm-exclusive-fixture`
is destructive and requires a verified exclusive fixture, compiled Go test binary,
private TLS/configuration receipts and module package. The sweep module ceiling
must be 8192. Final mode verifies the rebuilt default. Never use shared data.
`report.py <result-directory>` audits archived journals with standard-library Python.

# Verification plan

- Run exact SQL on Redis Software with verified active 4× QPF. Require equal independent aggregates, a runtime cap hit with the gate off, and a metadata proof with fewer decoded rows when enabled.
- Confirm the same oversized physical leaf still enters the module plan when an eligible predicate narrows it under the cap. Cover residual and cross-equality protection directly.
- On dedicated EC2, capture canonical Q72's stages, cap receipts, decoded rows, IPC bytes and latency with result parity.

[Intent](intent.md) · [Specification](spec.md)

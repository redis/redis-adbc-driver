# Verification plan

- Check signed day shifts, strict bounds, NULLs and date32 overflow. Run exact SQL checks on Redis Software with active, verified 4× QPF and compare decoded rows and receipts.
- Independently calculate the compound probe's complete ordered selections, including duplicate cross keys, ambiguous source rows, NULLs and a removed target. Compare an isolated same-binary fanout benchmark under both gates.
- Verify canonical TPC-DS Q72 and separately gated synthetic controls on dedicated EC2. Record timings, exact parity, consumed Arrow rows and IPC bytes.

[Intent](intent.md) · [Specification](spec.md)

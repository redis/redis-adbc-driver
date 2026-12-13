# Intent: bounded cross-column text OR pushdown

Date: 2026-12-13. Source baseline: `7a9ce423`. Status: implementation and dedicated EC2 verification complete; draft review pending. Requestor: repository user; author: Codex.

Original TPC-DS Q7 still runs joins/aggregates in the client because the projection profile omits required fields and its promotion condition is an OR across two columns. Correct required explicit fixture projections separately from adding execution coverage. Push bounded same-relation text equality OR into a capable module while preserving SQL WHERE truth, NULLs and duplicate multiplicity.

[Specification](spec.md) · [Plan](plan.md). Approval and release are not implied by this record.

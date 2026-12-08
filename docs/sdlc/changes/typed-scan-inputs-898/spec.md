# Contract

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Status: implementation and local/EC2 validation complete; review and CI pending.

Only internal immutable managed aggregate projections with no residual, sort/limit, ties, GPU/subquery budget, live/unmanaged or HASH-fetch alternate plan may bind typed cursor slots. Unsupported requests select the existing path before dispatch. Shared RESP framing/attributes/warnings and cursor-ID recovery validate a complete owned frame before typed conversion. Slot spans live only through synchronous consumption; retained Values/Arrow data own bytes. Native projected HMGET framing, batching and merge precedence remain unchanged, including missing/default/null, row-ID and error order. Retain the 16 MiB cursor frame cap and bound retained slot storage. Close/cancellation cannot resurrect buffers. No retry through another decoder after an uncertain response. No persisted storage or public configuration changes.

Fresh canonical profiles precede the comparison. Run complete fetched-result validation on all four engines for SSB/TPC-H/TPC-DS at SF 0.1 only, on Software RAM with active verified 4x QPF, TLS/RESP3, one EC2 host per suite and matched CPU/memory limits. Separate native timings from instrumented CPU/allocation profiles. Report historical and same-host comparisons, failures/regressions and all cleanup; do not infer latency gains from allocation savings. See [intent](intent.md) and [plan](plan.md).

See [validation](validation.md) for measured results and checks.

# Verification plan

- Check duplicates, unmatched NULLs, input order, unsupported key types,
  cancellation, and fanout fallback in the positional FULL join.
- Verify the exact results and counters of a nested grouped-window FULL join
  with both gates disabled, enabled separately, and enabled together on
  Redis Software with active verified 4× QPF.
- Compare the same gates on canonical TPC-DS Q51, including the retained row
  counts and full-fetch latency on dedicated Arm64.

[Intent](intent.md) · [Specification](spec.md)

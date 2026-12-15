# Implementation and evidence plan

See [intent](intent.md) and [spec](spec.md).

1. Add independent V3 capability and persist/restore typed wide pages.
2. Capture insertion pages alongside sorted pages under existing ownership.
3. Select insertion output in fastest, retain compatible Arrow arrays, convert
   narrow numeric/date/string arrays by column, and verify full width, types,
   ownership, byte-budget fallback and insertion ordering.
4. Run focused race/protocol/ACL checks on verified Software 4× QPF.
5. Run baseline, candidate and same-binary HASH controls on two dedicated EC2
   hosts with identical full-process timing boundaries and complete value/order validation.
6. Record measured runtime and storage/load tradeoffs, review correctness/lifecycle,
   security/ownership and evidence per REVIEW.md, update draft PRs, clean resources.

Completed: final runtime `525cbde3` / module `6f78217`, 65 selected race tests per
host, vet, native protocol/RDB/ACL checks and 140 successful fully validated wide
exports. Redis final 1.011/1.046 s, same-binary HASH 2.371/2.396 s, PostgreSQL
1.351/1.358 s. See [full method and review](../../../../benchmarks/wide-transfer/arrow-postgresql/FULL_SEGMENTS.md)
and [validation receipt](../../../../benchmarks/wide-transfer/arrow-postgresql/results-ec2-full-segment-2026-12-15/validation.json).
The two failed initial telemetry warmups remain explicitly excluded and preserved.
Self-review covered all REVIEW.md passes; no human approval has been claimed.

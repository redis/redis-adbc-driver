# Implementation and evidence plan

See [intent](intent.md) and [spec](spec.md).

1. Add independent V3 capability and persist/restore typed wide pages.
2. Capture insertion pages alongside sorted pages under existing ownership.
3. Select insertion output in fastest and verify full width, types and ordering.
4. Run focused race/protocol/ACL checks on verified Software 4× QPF.
5. Run baseline, candidate and same-binary HASH controls on two dedicated EC2
   hosts with identical full-process timing boundaries and complete value/order validation.
6. Record measured runtime and storage/load tradeoffs, review correctness/lifecycle,
   security/ownership and evidence per REVIEW.md, update draft PRs, clean resources.

Validation and benchmark results pending. No human review has been claimed.

# Implementation and verification

- Cover signed sparse left keys, zero-count buckets, duplicate and NULL customer keys, NULL count operands, and right-only matches.
- On Redis Software with active 4× QPF and Arrow, compare the new and previous paths and check the `projected_left_histogram_keys` counter. Verify duplicate or NULL left keys retain the prior execution.
- Compare full fetches of unmodified TPC-H Q13 on dedicated Arm64 EC2 with the original projection profile.

[Intent](intent.md) · [Specification](spec.md)

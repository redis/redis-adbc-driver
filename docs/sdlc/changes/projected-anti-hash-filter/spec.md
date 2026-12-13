# Specification

Eligible requests read a single published managed RAM snapshot and have a
top-level NOT EXISTS against an unfiltered projected integer key. Before
adding the complement bitmap, verify that earlier predicates cannot fail.
An already evaluated scalar value can qualify when its comparison is
known safe. Do not evaluate a scalar to gain eligibility. Keep the
original query's residual and exact snapshot checks.

Apply the existing keyset's bytes only after it is complete. Retain NULL
and values outside its range. Older module versions without the optional
capability, unsupported scan shapes, and unavailable complete keysets
retain the previous path.

Use `REDIS_ARROW_SEGMENT_ANTI_HASHFILTER=0` for gate comparisons.
`segment_semijoin_hash_filtered_rows` counts rows omitted by native HASH
filter pages that carry the complement bitmap.

[Intent](intent.md) · [Verification plan](plan.md)

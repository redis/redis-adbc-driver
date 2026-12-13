# Specification

An otherwise eligible anti-bitmap scan on a single immutable managed
snapshot may keep one ascending internal row-ID sort key. Snapshot
index candidates and exact directories supply ascending row IDs.
The HASH filter returns survivors at their original input positions.
Keep the sort request through binding and scan construction, so other
ordered-read decisions still see it.

Decline other sort keys, descending order, limits, and visibility
overrides. Keep all existing proof, snapshot, and fallback checks.
The residual continues to evaluate in the driver. Set
`REDIS_ARROW_ORDERED_ANTI_HASHFILTER=0` for a same-binary comparison.
Use the existing `segment_semijoin_hash_filtered_rows` receipt.

[Intent](intent.md) · [Verification plan](plan.md)

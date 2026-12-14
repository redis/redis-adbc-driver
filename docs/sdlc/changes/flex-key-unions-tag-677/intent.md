# Intent

2026-12-07. Requested in a Claude Code session: "work on 675, 677, 679 and 757",
with "use aws ec2 instances if needed". This record covers
[#677](https://github.com/redis/redis-adbc-driver/issues/677) on `main`
`9fd8361d`. See [spec](spec.md) and [validation](validation.md).

## Problem

Search evaluates a union of single-value NUMERIC ranges, `(@k:[v v] | …)`, at a
high cost per term: about 45 µs on RAM, and 12–16 ms on Flex at SF1. A TAG
union of the same values costs about 1.4 µs and 0.17 ms per term respectively.
[The Q3/Q10 change](../flex-q3-q10-tag-key-mirror/intent.md) added a TAG mirror,
`__adbc_ktag_<column>`, for every integer column of a driver-created Flex
managed index. It used the mirror only for a streamed join's fact key demand.
The other integer key unions still use NUMERIC terms on a mirrored column:
- literal IN lists and OR-ed equalities;
- IN subqueries and semi-join index terms;
- semi-join page probes;
- native join lookups;
- row IN terms;
- Flex keyed semi-join batches.

They also refuse keys beyond ±2^53, which a NUMERIC term can't tell apart but
the mirror's decimal text can.

## Desired outcome

On a column with a TAG mirror, these unions use TAG terms, with the same
results, NULL rules and residual rechecks. Keys beyond ±2^53 are accepted where
the union is a TAG union of integer keys.

## Exclusions

- RAM indexes, and Flex indexes created before the mirror, have no mirror and
  keep NUMERIC unions. Mirroring integer columns on RAM, which needs a layout
  decision, remains open in #677.
- Term limits and cost models (`maxUnionTerms`, 256-key probe pages,
  `flexKeyedTermCost`) are unchanged.
- No index, row or storage-protocol change.

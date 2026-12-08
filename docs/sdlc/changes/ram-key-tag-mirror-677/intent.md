# Intent

2026-12-08. Requested in a Claude Code session: "work on 677 RAM mirroring".
After the RAM measurements below, the user decided: "mirror all integer
columns, same as Flex". This record covers the RAM part of
[#677](https://github.com/redis/redis-adbc-driver/issues/677) on `main`
`6061abd3`. See [spec](spec.md), [plan](plan.md) and
[validation](validation.md).

## Problem

[The Flex change](../flex-key-unions-tag-677/intent.md) made integer key unions
use the TAG key mirror, `__adbc_ktag_<column>`, that driver-created Flex
indexes have. RAM indexes had no mirror, so every RAM key union was still a
union of single-value NUMERIC ranges, `(@k:[v v] | …)`. #677 measured about
45 µs per NUMERIC term on RAM against 1.4 µs per TAG term, and asked to
measure the mirror's index memory, write amplification and column selection
before deciding.

## Desired outcome

New managed RAM indexes mirror the same integer columns as Flex, under the
same 90-attribute budget, and RAM key unions on a mirrored column use TAG
terms. Results, NULLs, exactness and residual rechecks stay the same.

## Exclusions

- Live, unmanaged, adopted, key-row, foreign and application-index tables get
  no mirror: their integer fields need not hold the driver's canonical text.
- No storage-protocol change and no rewrite of existing layouts. A table uses
  the mirror once all its indexes have it.
- Term limits are unchanged, including the 1,000-value limit above which an
  `IN` list scans the table.
- Analytical workloads on RAM were not measured: OLAP benchmarks run on Flex.

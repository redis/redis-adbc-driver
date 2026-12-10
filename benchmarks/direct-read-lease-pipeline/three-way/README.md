# Direct-read lease pipeline: three-way comparison

Date: 2026-12-09 (runs 05:46–05:47 UTC on 2026-12-10). [Provenance](provenance.json); round 1 and method in the [parent README](../README.md).

Round 1 found an oldest-overlay p95 rise of 0.28 ms for the form that sends both direct-read lease checks in the row-read pipeline. This round tests whether that rise reproduces, and whether sending only the first check avoids it. Three builds ran 30 times each on the Linux route, interleaved in all six orders, on a new fixture with the round-1 configuration:

- **baseline**: `51afd10e`, both checks standalone.
- **both**: `2883d9ad`, both checks in the newest segment's `HMGET` pipeline.
- **first**: [first-check.patch](first-check.patch) on `2883d9ad`, only the first check in the pipeline and the second standalone. Not committed.

**The round-1 tail rise did not reproduce: oldest-overlay p95 for both-checks was −0.07 ms (interval −0.36 to +0.24). The only clear median change was the both-checks single-segment hit: −0.041 ms (−0.070 to −0.015). First-check gave about half of that, and no change was clear in any case.** On this evidence the change keeps the both-checks form.

## Linux network namespace, 30 runs each

600 unhooked samples per case and build. Δ is the pooled difference from the baseline; intervals resample whole runs ([interval.csv](interval.csv)). "Lease checks" counts lease validations sent per statement, including the final statement check.

| Case | Round trips (baseline / both / first) | Lease checks | Δp50 both (ms) | Δp50 first (ms) | Δp95 both (ms) | Δp95 first (ms) |
|---|---:|---:|---:|---:|---:|---:|
| single_segment_hit | 11 / 9 / 10 | 3 / 3 / 3 | **−0.041 (−0.070 to −0.015)** | +0.002 (−0.039 to +0.045) | −0.051 (−0.264 to +0.220) | −0.036 (−0.256 to +0.182) |
| single_segment_absent | 12 / 11 / 11 | 3 / 4 / 3 | +0.006 (−0.029 to +0.028) | −0.011 (−0.049 to +0.022) | −0.290 (−0.514 to +0.124) | +0.015 (−0.283 to +0.453) |
| overlay_newest | 11 / 9 / 10 | 3 / 3 / 3 | −0.025 (−0.063 to +0.006) | −0.014 (−0.047 to +0.013) | +0.278 (+0.013 to +0.468) | +0.081 (−0.182 to +0.313) |
| overlay_oldest | 15 / 14 / 14 | 3 / 4 / 3 | +0.007 (−0.031 to +0.047) | −0.026 (−0.065 to +0.014) | −0.070 (−0.356 to +0.236) | +0.080 (−0.246 to +0.522) |

Baseline pooled medians were 0.737, 0.735, 0.822 and 0.977 ms; per-variant values are in [comparison.csv](comparison.csv). First-check against both-checks: hit median +0.043 ms (+0.007 to +0.083), the only other clear median difference.

One of the eight p95 differences from the baseline has an interval that excludes zero: both-checks overlay_newest, a case round 1 found unchanged. First-check against both-checks on the miss also does (+0.30 ms, +0.02 to +0.52), the opposite direction from round 1's concern. Read the p95 differences as noise at this sample size. Run medians ranged from 0.58 to 1.74 ms, far more than any difference above.

A post hoc view ([paired.csv](paired.csv)) compares run medians within each block of three. It agrees: both-checks hit −0.044 ms (lower in 21 of 30 blocks), first-check hit −0.022 ms (20 of 30), no consistent change for the miss.

## Where the time went

Hooked stage medians, single-segment hit ([stages.csv](stages.csv)):

| Stage | baseline | both | first |
|---|---|---|---|
| Standalone lease checks | 3, 0.193 ms | 1, 0.075 ms | 2, 0.141 ms |
| Row read | `HMGET`, 0.058 ms | with both checks, 0.080 ms | with first check, 0.069 ms |
| Statement total, hook subtracted | 0.845 ms | 0.758 ms | 0.834 ms |

Each merged check adds about 0.01 ms to the row read's round trip and removes a standalone check of about 0.05–0.07 ms (hooked). The hook's per-round-trip cost is not fully subtracted, so use the unhooked numbers above for latency.

## macOS published port

Two runs of each build, 40 samples per case. Single-segment hit 2.159 / 2.137 / 2.031 ms, miss 2.219 / 1.960 / 2.011 ms (baseline / both / first). The overlay cases are dominated by the published-port reply delay recorded in [point-valid-isolation](../../point-valid-isolation/README.md) (medians 15–23 ms with wide spread). Too few runs for a claim.

## Interpretation

- The round-trip reduction is deterministic for both forms. On this same-host route it is worth about 0.04 ms (about 5%) for a newest-segment hit with both checks merged, and about half that with only the first.
- Neither form showed a reproducible latency cost. Both-checks still sends one more lease validation for misses and older-segment hits (4 instead of 3). Its server cost is too small to see here; server CPU was not measured.
- The saving should grow with network latency between client and server. That route was not measured.

## Limits

As in round 1: one laptop fixture through Docker Desktop, one client, a three-row table, cases always in the same order inside a run, and intervals that assume runs are exchangeable. The first-check build also carried its matching unit-test edits; the stage profile source was identical in all builds. The first-check form was not run through the Software suites (they were stopped once this result decided against it).

## Reproduce

Offline, from this directory: `python3 compare.py comparison`; `runs`, `interval`, `paired` and `stages` regenerate the other CSV files. To rerun, build the three variants as in [provenance](provenance.json) and run them in `compare.py`'s declared order on a fixture configured as in round 1. The test clears its database; never point it at an application database.

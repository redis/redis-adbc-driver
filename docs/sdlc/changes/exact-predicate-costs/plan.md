# Implementation and validation plan

Date: 2026-12-13. Baseline: driver `63ae0d12`. Status: validated.
[Intent](intent.md) · [Contract](spec.md)

- Add bounded complete-distribution and pair validators plus normalized range,
  OR-union and set-joint helpers in `go/arrow_predicate_cost.go`.
- Integrate factors once per relation into existing multiway costing, preserving
  legacy handling for unconsumed filters and exposing applied-factor counters.
- Aggregate optional module typed-group-memo and numeric-slot-read diagnostics.
- Test NULLs, duplicate alternatives, repeated constraints, open/extreme/date
  bounds, invalid/truncated statistics, overlapping predicates, primary page
  bounds and actual join-order flips. Negative scalar/no-stats cases allocate zero.
- Run the full sequential unit suite, vet, formatting and source diff checks.
- Run dedicated Software/4x-QPF default and isolated same-binary ABBAABBA
  controls. One fact fixture is reused for three small dimension fixtures;
  every warmup/timing checks fully fetched COUNT/SUM against independent fixture
  arithmetic. Separate diagnostic queries assert actual plan order and counters.
- Retain all original TPC workload results and regressions and publish immutable
  source/binary/SQL identities and verified EC2 cleanup before opening draft PRs.

## Validation results

Full sequential Go unit tests and `go vet ./...` passed after the cached-OR
receipt correction. Changed Go files are formatted and `git diff --check` is
clean. Complete-statistics negatives, min/max integer boundaries, NULL/duplicate
fixtures, all three planner order changes, zero-allocation scalar/no-stats
paths, and tight build/probe receipt rejection are covered by unit tests.

Dedicated Redis Software hosts independently verified active 4x QPF. The
driver controls used measured driver source
`2b2eac97b59dd95c135a390175712368b1a0bfc1`, with one compiled Go test binary
across default and isolated profiles. An initial merge of main changed only
README content. After measurement, main advanced through `2fe5ecd4` to `0f1b72cb`; its further
runtime changes were merged and checked by the full unit suite and vet, but
were not rerun on EC2. Timings describe only the pinned measured source, not
the later integrated PR head. Forty-eight ABBAABBA
records passed fully fetched COUNT/SUM oracles, actual join-order changes and
target applied-factor counters. Each record has one warmup and seven timed
queries; separate untimed queries retain plan and metrics receipts.

The following are medians of four per-setting seven-sample medians. Ratios are
off/on, so values below 1 are regressions. These are synthetic mechanism controls,
not TPC suite speedups.

| Profile | Feature | Off ms | On ms | Off/on |
| --- | --- | ---: | ---: | ---: |
| Default | Range | 6.6146 | 4.8963 | 1.3509x |
| Default | Cross-column OR | 6.9736 | 5.2830 | 1.3200x |
| Default | Correlated sets | 16.9243 | 15.1264 | 1.1189x |
| Isolated | Range | 23.3871 | 24.8271 | 0.9420x |
| Isolated | Cross-column OR | 23.6307 | 25.5184 | 0.9260x |
| Isolated | Correlated sets | 30.7404 | 29.3080 | 1.0489x |

The isolated profile disables managed page pruning, indexed probes, memoization,
parallel joins and native filter reordering. Range and OR regress there despite
the verified estimate and order changes; a more accurate estimate does not
guarantee faster execution. Default-path gains must not hide those regressions.

The historical `a53191854a032b52ebb8e2e13f28989cf2fcefb9` attempt passed eight
range control records, then failed its first OR query because receipt validation
omitted cached V7 OR leaves. It is retained separately from the uniform final
source run. The final source fixes validation bounds without changing those
queries, fixtures or estimators.

The combined five-feature candidate also ran the unchanged selected workload:
all 13 SSB queries, TPC-H 3/6/12/14, and TPC-DS 3/7/19/55/82/96. Baseline/on
geometric-mean ratios were SSB 0.98377x, TPC-H 0.99040x, and TPC-DS 0.87423x.
TPC-DS 3 regressed from 12.175 to 25.635 ms (0.4749x), without an established
cause. These results do not establish an overall workload improvement or
attribute effects to one driver statistic. Dedicated EC2 instances were
terminated, with volume/network cleanup and zero remaining owned resources
verified in retained receipts.

[Immutable EC2 report and raw receipts](https://github.com/Redislabs-Solution-Architects/apachearrow-module/blob/75ee7a70f3bd4b1be4585007b87897bcbd218516/docs/performance/results/postgresql-five-ec2-2026-12-13/README.md)
contain the full source/binary identities, selected SQL timings, same-binary
controls, independent audit and EC2 deletion verification. The baseline collector
was frozen before candidate execution; new optional counter fields absent from
its workload output are unavailable, rather than zero. Direct Go control
receipts retain the new counters.

## PR #1025 integration repair (2026-12-13)

Merged main `0f1b72cb9` into PR head `d3f3501c`, resolving the metrics-struct
conflict by retaining both the predicate-cost/module counters and main's
streamed-distinct counter. The automatic table-join merge retains main's
fixed group-key reduction alongside the predicate-cost diagnostics and receipt
validation. This is an integration repair with no new feature contract.

Validation of the merged tree: `go vet ./...`, formatting and
`git diff --check` passed. From `go/`,
`env -u REDIS_URI go test -count=1 -p 1 ./...` passed across all packages
(root package: 53.737s; Redis-dependent cases skip without an endpoint). No Redis
integration or EC2 benchmark rerun was performed for this merge; the historical
measurements above remain tied to their original source.

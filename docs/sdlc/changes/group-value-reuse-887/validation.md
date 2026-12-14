# Validation and review

Primary validation completed 2026-12-08 UTC for [PR #890](https://github.com/redis/redis-adbc-driver/pull/890),
addressing [#887](https://github.com/redis/redis-adbc-driver/issues/887).
Native, profile and supplemental memory validation, independent agent evidence
review and cleanup are complete.
Human maintainer review remains outstanding. See [intent](intent.md),
[spec](spec.md), [plan](plan.md) and the
[full study](../../../../benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/README.md).

## Frozen source and scope

Baseline: `70dd374c9174e76de3f356d6908db49645a7ea27`, main including #882/#883.
Changed: `cdef5bd878c63ee528ab077e6cf6ab6b064bec41`. Later support/test commits
`20703948` and `aee53ead` do not change the measured production implementation.
Both sources retain the 16-MiB raw RESP cursor buffer and disabled HASH batching.
Only the typed partial combiner reuses group-expression scratch. Generic grouping
consumers retain owning storage; encoding, exact arithmetic, evaluator order,
SQLSTATEs, snapshot/spill admission and transport are unchanged.

## Correctness checks

- Full frozen-source Linux Redis Software suite: **1,802 top-level passes,
  464 capability/opt-in skips, zero failures**. A separate three-shard RAM
  fixture had verified active 4x QPF before tests. It ran after SSB native
  timing/export completed; no measured queries overlapped correctness work.
- Pure Go suite: all packages passed, root package 51.368 seconds.
- Focused race checks: passed, 2.624 seconds.
- `go vet ./...`, native shared-library build and generated-function inventory:
  passed.
- Benchmark/support Python checks: **173 tests, 170 passed and 3 optional
  skips**, 21.162 seconds. Corrected memory helper tests, vet and Linux ARM64
  cross-compilation passed; nine focused Python memory/report checks passed.
- Focused live Software coverage: **10 passes, zero skips**, 40.421 seconds.
  Effective RAM/4x QPF configuration was verified before testing.

Coverage includes group evaluation/ownership, NULL/exact values, generic grouping
consumers, scratch clearing on error/flush, cancellation and existing fallback
semantics. The [synthetic allocation benchmark](../../../../benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/microbench/README.md)
uses three repeats and the unchanged key encoding; it is separate from native
query timing. The [Software receipt](../../../../benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/software-validation.json)
retains final source and effective server proof. Raw test logs remain private.

## Native benchmark and profile evidence

All SSB 13, TPC-H 22 and TPC-DS 99 queries at SF 0.1 completed on Redis Software
RAM, DuckDB, PostgreSQL ADBC and ClickHouse Arrow in both passes: **4,288 fully
fetched, independently validated outputs**. Each query/engine has one warm-up
and three timed outputs. Three dedicated EC2 m7g.2xlarge hosts reused their
baseline fixtures for changed runs. Software used one active benchmark shard,
verified active 4x QPF, six Search workers, `mnp`, 32 connections, noeviction,
TLS and RESP3. Resource limits and transport differences are documented in the
study; these are not equal-cost or official TPC results.

Validation compares complete disk-backed multisets with duplicates/NULLs,
relative numeric tolerance 1e-7 and absolute 1e-6. It does not assert ordering
or exact Arrow physical types. Source/SQL/library/package/resource and all six
runtime harness identities are retained. No larger scale or historical result
was relabeled. The existing scoped TPC-DS Q78 reference correction is unchanged.

Redis sums of per-query medians changed from **4.111612 to 4.102542 seconds**
(SSB), **30.328767 to 29.432196** (TPC-H), and **99.347295 to 98.392949**
(TPC-DS). Every query increase is retained. Baseline-first ordering and three
samples do not establish statistical significance or isolate every timing change;
other products also varied between passes.

Q1/Q9/Q4/Q76 have three instrumented Go executions per source: **24 attribution
profiles**, with matching exact typed result multisets and row counts. Q1's
median allocated bytes fell **1,853,030,848 to 1,568,602,304** (15.35%); objects
fell **41,378,818 to 40,195,070**, with **591,973 commands** unchanged. Q9's
allocated bytes are slightly higher. Go Arrow/profiling/diagnostics/PING perturb
these controls; native C Arrow timings remain primary. PING includes network,
client scheduling/GC and finite/dropped samples, not server-only latency or SLO
load. Allocation traffic does not establish lower peak memory.

## Supplemental memory controls and completion

Supplemental memory controls passed: 24 fresh processes across the same
four queries, two sources and three repeats, separate from the native/profile
counts. They disable CPU/allocation profiling, diagnostics, PING and telemetry;
record 10-ms sampled HeapAlloc, post-fetch/post-GC heap, process RSS and fresh
client-cgroup memory; and validate exact typed results against primary profiles.
Sampled peaks are lower bounds including garbage, post-GC heap includes results
and open handles, RSS includes startup, and cgroup values include runtime/native
memory and charged page cache. Sampling/forced GC perturb these Go Arrow runs.

The [memory audit](../../../../benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/memory-controls/audit.json)
passed all 24 fresh processes. The [report](../../../../benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/memory-controls/RESULTS.md)
retains every trial: Q1 peaks fell, Q9/Q76 peaks increased and post-GC retained
heap was broadly similar. No universal memory improvement is claimed. The
[rejected first attempt](../../../../benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/memory-controls/REJECTED_ATTEMPT.md)
is documented; corrected same-snapshot Linux RSS measurements were rerun for
both sources with identical test SHA-256
`759c6444f9bcd840af6256fdf93a50cc287dca669778d2d53238919830690f22`.

Independent primary and supplemental evidence reviews passed. The
[cleanup receipt](../../../../benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/cleanup.json)
confirms all three instances terminated, no owned root volumes and removal of
the temporary security group and local fixture. Estimated compute was $0.7722,
with exclusions/rate recorded in the receipt. The
[publication audit](../../../../benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/publication-audit.json)
checks exact deployment-secret exclusion, strict JSON, local links and frozen
production sources. Credentials, Software licenses, policy/owner records,
infrastructure identifiers, raw logs and pprof files remain private.
No merge or human approval is inferred from agent checks.

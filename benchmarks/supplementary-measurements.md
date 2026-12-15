# Supplementary performance measurements

[Main performance comparisons](../README.md#performance-benchmarks).

Wide exports and individual operator tests help explain specific execution
paths. Their results do not establish SSB, TPC-DS or TPC-H performance in other
table modes.

<a id="olap-wide-scans-by-table-mode"></a>

## Wide Arrow exports

The latest December 15 comparison exports **100,000 rows × all 105 columns**,
including timestamps, from insertion-ordered typed segments on **two dedicated
m7g.2xlarge EC2 hosts**. Both engines use ADBC and matching full-process clocks:
worker startup/imports, source schema read, connection, execute, complete typed
Arrow fetch, IPC file output and shutdown. Each cell is a median of six measured
exports after one warmup per engine and host.

| Managed wide export | Host A (s) | Host B (s) |
|---|---:|---:|
| **Redis Arrow, typed segments, automatic fastest** | **1.011** | **1.046** |
| PostgreSQL ADBC, binary COPY, same campaign | 1.351 | 1.358 |
| Redis Arrow, same binaries/data, segment output disabled | 2.371 | 2.396 |
| Redis Arrow, fresh prior merged baseline | 2.278 | 2.308 |

Redis uses **23–25% less elapsed time than PostgreSQL** on this fixture and
**56–57% less than its same-binary HASH control**. Every type, value and row
multiplicity was independently validated; every Redis export also preserved
insertion order. All 140 successful exports across baseline, intermediate and
final campaigns passed. Two excluded early warmups caught a row-metric bug,
which was fixed before the reported campaigns.

V3 pages cover timestamps and up to 128 fields. The read performs **zero row HASH
accesses** and converts output by column, retaining compatible Arrow buffers.
Eligible fresh managed Arrow loads capture these pages automatically in `fastest`;
existing generations are not backfilled. Overlays, residuals, partial coverage and
unsupported contexts retain HASH execution. Extra capture/storage work occurs at
load time, outside this read benchmark. Software used RAM, a 4 GiB noeviction
database and active verified **4× QPF**; Redis used TLS and local PostgreSQL did not.

[Implementation, limits, all campaigns, failures, checks and audited results](wide-transfer/arrow-postgresql/FULL_SEGMENTS.md).

<details>
<summary>Earlier export campaigns and historical table modes</summary>

The [earlier typed-filter/covered-order campaign](wide-transfer/arrow-postgresql/SEGMENTS.md)
retains its original 105-column HASH timings and separate 17.7× ordered two-column
diagnostic; those clocks and revisions are distinct from this full-process result.
The [earlier typed HASH export](wide-transfer/arrow-postgresql/TYPED.md),
[driver profile](wide-transfer/arrow-postgresql/PROFILE.md), and
[one-pass module/PostgreSQL execution analysis](wide-transfer/arrow-postgresql/README.md)
retain their original revisions and results. The
[historical table-mode results](wide-transfer/arrow-postgresql/README.md#historical-table-mode-results)
retain the December 8 clients and timing boundaries. These follow-ups measure
managed Arrow mode only.

</details>

<a id="arrow-query-optimizations"></a>

## Arrow query optimization diagnostics

A separate December 15 comparison measured driver `05ba0eb` and module `91af367`
against the original stack, using synthetic query shapes. Both hosts used verified
TLS, AOF always, matched indexes/resources and active verified 4× QPF. Eligible
paths were automatic in `fastest`. Query clocks cover ExecuteQuery through final
fetch, materialization and release; setup, assignment and exact validation are
excluded. Values are medians of seven measured repetitions.

| Workload | Rows | Columns | Original stack A (ms) | Merged A (ms) | Merged B (ms) | A speedup |
|---|---:|---:|---:|---:|---:|---:|
| Filtered derived top-K | 8,192 | 1 | 55.838 | 10.419 | 9.754 | 5.359× |
| Filtered derived top-K | 100,000 | 1 | 567.794 | 28.901 | 28.520 | 19.646× |
| Managed projection | 2,048 | 3 | 19.123 | 19.058 | 18.066 | 1.003× |
| Managed projection | 2,048 | 13 | 28.938 | 29.514 | 28.685 | 0.980× |
| Managed projection | 2,048 | 32 | 51.253 | 52.825 | 50.815 | 0.970× |
| Managed projection | 2,048 | 64 | 85.363 | 56.436 | 55.025 | 1.513× |
| Managed projection | 2,048 | 105 | 156.660 | 72.129 | 69.829 | 2.172× |

The same-host gains are **1.51–2.17×** for dense projections and **5.36–19.65×**
for filtered top-K. Sparse 13/32-column controls were **2.0%/3.1% slower** and
retained their prior API. Same-module original-driver controls on both hosts
separate driver path selection from upstream module improvements.
[All 360 trials, including the earlier append comparison, source pins and controls](arrow-three-features/results/2026-12-15-merged/README.md).

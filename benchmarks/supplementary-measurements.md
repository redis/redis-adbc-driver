# Supplementary performance measurements

[Main performance comparisons](../README.md#performance-benchmarks).

Wide exports measure complete Arrow transfers. Their results do not establish
SSB, TPC-DS or TPC-H performance in other table modes. See also the separate
[Arrow query optimization diagnostics](arrow-query-optimizations.md).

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

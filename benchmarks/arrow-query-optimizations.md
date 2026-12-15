# Arrow query optimizations

[Main performance comparisons](../README.md#performance-benchmarks).

These synthetic operator tests measure individual execution paths. They do not
establish complete SSB, TPC-DS or TPC-H performance.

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

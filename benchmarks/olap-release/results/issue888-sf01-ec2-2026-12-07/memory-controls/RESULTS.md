# Supplemental client memory controls

24 fresh client processes; three trials per condition. All values below are MiB (bytes / 1,048,576). Every result matches the primary profile schema, row count and typed multiset digest.

This separate Go Arrow control samples HeapAlloc every 10 ms plus both endpoints. Its sampled peak is a lower bound and includes uncollected garbage. Post-GC retained heap includes fetched result strings and open statement/connection. Process RSS peak is Linux proc-status VmHWM through post-fetch capture, including startup; the separately recorded ru_maxrss counter can differ. Fresh-container cgroup peak includes runtime/native allocations and charged page cache through post-fetch capture. Sampling and forced GC perturb execution. These are not native timing measurements and cannot establish a universal peak-memory reduction.

Source commits: baseline `1564f8edeed3f424fe06e02ebb08afcb8e0800b0`, changed `45c90d9653922968ec2638e6293af791e4172a79`. Memory test SHA-256: `759c6444f9bcd840af6256fdf93a50cc287dca669778d2d53238919830690f22`.

## Medians of three trials

| Suite / query / source | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| [TPCH Q1 baseline](tpch/summary.json) | 90.903 | 4.250 | 169.734 | 104.152 |
| [TPCH Q1 changed](tpch/summary.json) | 103.320 | 4.257 | 183.379 | 117.586 |
| [TPCH Q9 baseline](tpch/summary.json) | 653.083 | 3.987 | 769.527 | 704.207 |
| [TPCH Q9 changed](tpch/summary.json) | 639.796 | 3.977 | 754.246 | 689.340 |
| [TPCDS Q4 baseline](tpcds/summary.json) | 410.600 | 4.030 | 520.254 | 455.527 |
| [TPCDS Q4 changed](tpcds/summary.json) | 414.766 | 4.002 | 540.707 | 475.426 |
| [TPCDS Q76 baseline](tpcds/summary.json) | 136.287 | 3.955 | 220.078 | 154.176 |
| [TPCDS Q76 changed](tpcds/summary.json) | 133.112 | 3.955 | 215.664 | 149.672 |

## All memory trials

| Suite / query / source / trial | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| TPCH Q1 baseline / 0 | 89.538 | 4.250 | 169.734 | 104.152 |
| TPCH Q1 baseline / 1 | 90.903 | 4.250 | 168.836 | 103.285 |
| TPCH Q1 baseline / 2 | 96.492 | 4.261 | 178.898 | 113.023 |
| TPCH Q1 changed / 0 | 103.320 | 4.244 | 183.379 | 117.586 |
| TPCH Q1 changed / 1 | 98.346 | 4.257 | 179.203 | 113.262 |
| TPCH Q1 changed / 2 | 104.804 | 4.280 | 185.539 | 119.445 |
| TPCH Q9 baseline / 0 | 653.083 | 4.002 | 769.527 | 704.207 |
| TPCH Q9 baseline / 1 | 601.939 | 3.963 | 712.320 | 647.082 |
| TPCH Q9 baseline / 2 | 669.535 | 3.987 | 782.859 | 717.512 |
| TPCH Q9 changed / 0 | 636.160 | 3.987 | 750.871 | 685.988 |
| TPCH Q9 changed / 1 | 657.058 | 3.947 | 772.121 | 706.906 |
| TPCH Q9 changed / 2 | 639.796 | 3.977 | 754.246 | 689.340 |
| TPCDS Q4 baseline / 0 | 406.898 | 4.030 | 520.254 | 455.527 |
| TPCDS Q4 baseline / 1 | 414.479 | 4.034 | 516.496 | 451.496 |
| TPCDS Q4 baseline / 2 | 410.600 | 3.997 | 529.254 | 464.227 |
| TPCDS Q4 changed / 0 | 414.766 | 4.000 | 517.129 | 451.652 |
| TPCDS Q4 changed / 1 | 427.179 | 4.039 | 582.469 | 517.379 |
| TPCDS Q4 changed / 2 | 405.911 | 4.002 | 540.707 | 475.426 |
| TPCDS Q76 baseline / 0 | 136.287 | 3.955 | 219.199 | 153.105 |
| TPCDS Q76 baseline / 1 | 132.414 | 3.965 | 220.078 | 154.176 |
| TPCDS Q76 baseline / 2 | 138.407 | 3.952 | 220.188 | 154.480 |
| TPCDS Q76 changed / 0 | 133.277 | 3.947 | 221.258 | 154.922 |
| TPCDS Q76 changed / 1 | 131.823 | 3.956 | 215.664 | 149.672 |
| TPCDS Q76 changed / 2 | 133.112 | 3.955 | 214.770 | 148.375 |

## Primary CPU-profile cumulative allocation

TotalAlloc measures cumulative Go allocation during ExecuteQuery plus full fetch, rather than retained or peak memory. These are the three separate instrumented primary profile trials, not the memory-control processes.

| Suite / query / source | Median MiB | Trial 0 / 1 / 2 MiB |
|---|---:|---|
| [TPCH Q1 baseline](../profiles/tpch/q1-baseline/summary.json) | 1495.984 | 1495.984 / 1495.991 / 1495.921 |
| [TPCH Q1 changed](../profiles/tpch/q1-changed/summary.json) | 1407.397 | 1407.397 / 1407.386 / 1407.421 |
| [TPCH Q9 baseline](../profiles/tpch/q9-baseline/summary.json) | 2414.518 | 2414.518 / 2414.149 / 2414.879 |
| [TPCH Q9 changed](../profiles/tpch/q9-changed/summary.json) | 2413.310 | 2413.310 / 2413.118 / 2413.808 |
| [TPCDS Q4 baseline](../profiles/tpcds/q4-baseline/summary.json) | 3799.062 | 3798.579 / 3799.177 / 3799.062 |
| [TPCDS Q4 changed](../profiles/tpcds/q4-changed/summary.json) | 3758.987 | 3758.485 / 3758.987 / 3759.118 |
| [TPCDS Q76 baseline](../profiles/tpcds/q76-baseline/summary.json) | 1249.465 | 1249.465 / 1249.225 / 1249.867 |
| [TPCDS Q76 changed](../profiles/tpcds/q76-changed/summary.json) | 1197.278 | 1197.278 / 1197.090 / 1197.811 |

# Supplemental client memory controls

24 fresh client processes; three trials per condition. All values below are MiB (bytes / 1,048,576). Every result matches the primary profile schema, row count and typed multiset digest.

This separate Go Arrow control samples HeapAlloc every 10 ms plus both endpoints. Its sampled peak is a lower bound and includes uncollected garbage. Post-GC retained heap includes fetched result strings and open statement/connection. Process RSS peak is Linux proc-status VmHWM through post-fetch capture, including startup; the separately recorded ru_maxrss counter can differ. Fresh-container cgroup peak includes runtime/native allocations and charged page cache through post-fetch capture. Sampling and forced GC perturb execution. These are not native timing measurements and cannot establish a universal peak-memory reduction.

Source commits: baseline `b3157cec1fe863556c072615564bd542c308b072`, changed `6f27b32aa407e4e1107d07e6115a85fff9bb7281`. Memory test SHA-256: `759c6444f9bcd840af6256fdf93a50cc287dca669778d2d53238919830690f22`.

## Medians of three trials

| Suite / query / source | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| [TPCH Q1 baseline](tpch/summary.json) | 100.103 | 4.272 | 182.895 | 116.879 |
| [TPCH Q1 changed](tpch/summary.json) | 103.897 | 4.267 | 182.379 | 117.500 |
| [TPCH Q9 baseline](tpch/summary.json) | 641.516 | 3.957 | 753.508 | 688.227 |
| [TPCH Q9 changed](tpch/summary.json) | 623.712 | 3.999 | 737.094 | 672.867 |
| [TPCDS Q4 baseline](tpcds/summary.json) | 415.876 | 3.993 | 558.113 | 492.812 |
| [TPCDS Q4 changed](tpcds/summary.json) | 408.541 | 4.008 | 549.965 | 485.273 |
| [TPCDS Q76 baseline](tpcds/summary.json) | 132.705 | 3.966 | 216.242 | 149.691 |
| [TPCDS Q76 changed](tpcds/summary.json) | 129.997 | 3.944 | 213.980 | 148.293 |

## All memory trials

| Suite / query / source / trial | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| TPCH Q1 baseline / 0 | 105.541 | 4.282 | 185.031 | 119.262 |
| TPCH Q1 baseline / 1 | 98.981 | 4.272 | 180.574 | 114.676 |
| TPCH Q1 baseline / 2 | 100.103 | 4.250 | 182.895 | 116.879 |
| TPCH Q1 changed / 0 | 98.420 | 4.280 | 175.328 | 110.211 |
| TPCH Q1 changed / 1 | 103.897 | 4.245 | 182.379 | 117.500 |
| TPCH Q1 changed / 2 | 108.984 | 4.267 | 188.941 | 124.000 |
| TPCH Q9 baseline / 0 | 659.976 | 3.928 | 776.992 | 711.332 |
| TPCH Q9 baseline / 1 | 626.917 | 4.004 | 739.328 | 674.137 |
| TPCH Q9 baseline / 2 | 641.516 | 3.957 | 753.508 | 688.227 |
| TPCH Q9 changed / 0 | 623.712 | 3.999 | 737.094 | 672.867 |
| TPCH Q9 changed / 1 | 659.813 | 3.991 | 771.316 | 706.512 |
| TPCH Q9 changed / 2 | 605.066 | 4.009 | 714.641 | 650.395 |
| TPCDS Q4 baseline / 0 | 413.002 | 3.993 | 516.664 | 450.508 |
| TPCDS Q4 baseline / 1 | 430.447 | 4.050 | 568.320 | 502.930 |
| TPCDS Q4 baseline / 2 | 415.876 | 3.986 | 558.113 | 492.812 |
| TPCDS Q4 changed / 0 | 423.644 | 4.011 | 570.582 | 505.953 |
| TPCDS Q4 changed / 1 | 408.541 | 4.008 | 549.965 | 485.273 |
| TPCDS Q4 changed / 2 | 407.661 | 3.998 | 542.082 | 477.516 |
| TPCDS Q76 baseline / 0 | 133.183 | 3.966 | 215.426 | 149.559 |
| TPCDS Q76 baseline / 1 | 132.705 | 3.946 | 218.504 | 151.395 |
| TPCDS Q76 baseline / 2 | 132.049 | 3.974 | 216.242 | 149.691 |
| TPCDS Q76 changed / 0 | 127.186 | 3.942 | 213.980 | 148.293 |
| TPCDS Q76 changed / 1 | 130.453 | 3.944 | 213.078 | 147.691 |
| TPCDS Q76 changed / 2 | 129.997 | 3.963 | 214.789 | 149.336 |

## Primary CPU-profile cumulative allocation

TotalAlloc measures cumulative Go allocation during ExecuteQuery plus full fetch, rather than retained or peak memory. These are the three separate instrumented primary profile trials, not the memory-control processes.

| Suite / query / source | Median MiB | Trial 0 / 1 / 2 MiB |
|---|---:|---|
| [TPCH Q1 baseline](../profiles/tpch/q1-baseline/summary.json) | 1407.449 | 1407.615 / 1407.449 / 1407.443 |
| [TPCH Q1 changed](../profiles/tpch/q1-changed/summary.json) | 1059.382 | 1059.362 / 1059.413 / 1059.382 |
| [TPCH Q9 baseline](../profiles/tpch/q9-baseline/summary.json) | 2413.301 | 2413.301 / 2413.139 / 2413.822 |
| [TPCH Q9 changed](../profiles/tpch/q9-changed/summary.json) | 2412.990 | 2412.829 / 2412.990 / 2413.393 |
| [TPCDS Q4 baseline](../profiles/tpcds/q4-baseline/summary.json) | 3758.882 | 3758.551 / 3759.002 / 3758.882 |
| [TPCDS Q4 changed](../profiles/tpcds/q4-changed/summary.json) | 3754.854 | 3754.681 / 3754.854 / 3754.927 |
| [TPCDS Q76 baseline](../profiles/tpcds/q76-baseline/summary.json) | 1197.284 | 1197.284 / 1197.171 / 1197.749 |
| [TPCDS Q76 changed](../profiles/tpcds/q76-changed/summary.json) | 1185.347 | 1185.347 / 1185.314 / 1185.768 |

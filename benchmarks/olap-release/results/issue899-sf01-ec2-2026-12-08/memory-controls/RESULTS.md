# Supplemental client memory controls

24 fresh client processes; three trials per condition. All values below are MiB (bytes / 1,048,576). Every result matches the primary profile schema, row count and typed multiset digest.

This separate Go Arrow control samples HeapAlloc every 10 ms plus both endpoints. Its sampled peak is a lower bound and includes uncollected garbage. Post-GC retained heap includes fetched result strings and open statement/connection. Process RSS peak is Linux proc-status VmHWM through post-fetch capture, including startup; the separately recorded ru_maxrss counter can differ. Fresh-container cgroup peak includes runtime/native allocations and charged page cache through post-fetch capture. Sampling and forced GC perturb execution. These are not native timing measurements and cannot establish a universal peak-memory reduction.

Source commits: baseline `88e23655e408a7787c80beeebc13021c69f15d3b`, changed `3510a074d2a9e2ebf7b99b8bf55d50e2a1aa359c`. Memory test SHA-256: `759c6444f9bcd840af6256fdf93a50cc287dca669778d2d53238919830690f22`.

## Medians of three trials

| Suite / query / source | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| [TPCH Q1 baseline](tpch/summary.json) | 124.085 | 4.267 | 203.871 | 138.945 |
| [TPCH Q1 changed](tpch/summary.json) | 108.254 | 4.284 | 186.473 | 121.762 |
| [TPCH Q9 baseline](tpch/summary.json) | 645.034 | 3.957 | 760.898 | 696.277 |
| [TPCH Q9 changed](tpch/summary.json) | 657.685 | 3.998 | 769.168 | 704.375 |
| [TPCDS Q4 baseline](tpcds/summary.json) | 414.252 | 4.004 | 522.344 | 456.855 |
| [TPCDS Q4 changed](tpcds/summary.json) | 418.468 | 4.012 | 522.430 | 457.172 |
| [TPCDS Q76 baseline](tpcds/summary.json) | 132.363 | 3.943 | 213.504 | 148.215 |
| [TPCDS Q76 changed](tpcds/summary.json) | 133.283 | 3.950 | 215.449 | 150.438 |

## All memory trials

| Suite / query / source / trial | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| TPCH Q1 baseline / 0 | 124.085 | 4.306 | 204.059 | 139.062 |
| TPCH Q1 baseline / 1 | 126.873 | 4.246 | 203.871 | 138.945 |
| TPCH Q1 baseline / 2 | 111.231 | 4.267 | 189.578 | 124.457 |
| TPCH Q1 changed / 0 | 112.142 | 4.284 | 190.129 | 124.336 |
| TPCH Q1 changed / 1 | 108.254 | 4.322 | 186.473 | 121.762 |
| TPCH Q1 changed / 2 | 97.774 | 4.258 | 174.188 | 111.457 |
| TPCH Q9 baseline / 0 | 668.326 | 3.943 | 783.012 | 718.375 |
| TPCH Q9 baseline / 1 | 645.034 | 3.971 | 756.047 | 691.441 |
| TPCH Q9 baseline / 2 | 643.060 | 3.957 | 760.898 | 696.277 |
| TPCH Q9 changed / 0 | 645.991 | 3.998 | 759.973 | 695.898 |
| TPCH Q9 changed / 1 | 657.685 | 3.980 | 769.168 | 704.375 |
| TPCH Q9 changed / 2 | 662.801 | 4.006 | 778.941 | 713.789 |
| TPCDS Q4 baseline / 0 | 410.468 | 4.033 | 515.609 | 449.727 |
| TPCDS Q4 baseline / 1 | 414.252 | 3.998 | 522.344 | 456.855 |
| TPCDS Q4 baseline / 2 | 417.787 | 4.004 | 570.516 | 505.742 |
| TPCDS Q4 changed / 0 | 418.468 | 4.015 | 517.383 | 451.871 |
| TPCDS Q4 changed / 1 | 418.380 | 3.995 | 522.430 | 457.172 |
| TPCDS Q4 changed / 2 | 423.519 | 4.012 | 543.887 | 478.699 |
| TPCDS Q76 baseline / 0 | 129.412 | 3.903 | 213.504 | 148.215 |
| TPCDS Q76 baseline / 1 | 134.304 | 3.943 | 216.902 | 151.824 |
| TPCDS Q76 baseline / 2 | 132.363 | 3.979 | 213.184 | 147.859 |
| TPCDS Q76 changed / 0 | 131.223 | 3.933 | 213.750 | 148.488 |
| TPCDS Q76 changed / 1 | 133.283 | 3.959 | 217.789 | 151.691 |
| TPCDS Q76 changed / 2 | 133.589 | 3.950 | 215.449 | 150.438 |

## Primary CPU-profile cumulative allocation

TotalAlloc measures cumulative Go allocation during ExecuteQuery plus full fetch, rather than retained or peak memory. These are the three separate instrumented primary profile trials, not the memory-control processes.

| Suite / query / source | Median MiB | Trial 0 / 1 / 2 MiB |
|---|---:|---|
| [TPCH Q1 baseline](../profiles/tpch/q1-baseline/summary.json) | 1059.460 | 1059.454 / 1059.460 / 1059.520 |
| [TPCH Q1 changed](../profiles/tpch/q1-changed/summary.json) | 668.929 | 668.929 / 669.020 / 668.712 |
| [TPCH Q9 baseline](../profiles/tpch/q9-baseline/summary.json) | 2412.991 | 2412.991 / 2412.738 / 2413.465 |
| [TPCH Q9 changed](../profiles/tpch/q9-changed/summary.json) | 2412.947 | 2412.947 / 2412.832 / 2413.372 |
| [TPCDS Q4 baseline](../profiles/tpcds/q4-baseline/summary.json) | 3754.935 | 3754.587 / 3754.949 / 3754.935 |
| [TPCDS Q4 changed](../profiles/tpcds/q4-changed/summary.json) | 3754.929 | 3754.504 / 3754.929 / 3755.024 |
| [TPCDS Q76 baseline](../profiles/tpcds/q76-baseline/summary.json) | 1185.467 | 1185.467 / 1185.242 / 1185.949 |
| [TPCDS Q76 changed](../profiles/tpcds/q76-changed/summary.json) | 1185.480 | 1185.480 / 1185.154 / 1185.912 |

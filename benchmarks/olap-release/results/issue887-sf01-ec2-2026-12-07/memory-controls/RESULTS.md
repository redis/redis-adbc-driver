# Supplemental client memory controls

24 fresh client processes; three trials per condition. All values below are MiB (bytes / 1,048,576). Every result matches the primary profile schema, row count and typed multiset digest.

This separate Go Arrow control samples HeapAlloc every 10 ms plus both endpoints. Its sampled peak is a lower bound and includes uncollected garbage. Post-GC retained heap includes fetched result strings and open statement/connection. Process RSS peak is Linux proc-status VmHWM through post-fetch capture, including startup; the separately recorded ru_maxrss counter can differ. Fresh-container cgroup peak includes runtime/native allocations and charged page cache through post-fetch capture. Sampling and forced GC perturb execution. These are not native timing measurements and cannot establish a universal peak-memory reduction.

Source commits: baseline `70dd374c9174e76de3f356d6908db49645a7ea27`, changed `cdef5bd878c63ee528ab077e6cf6ab6b064bec41`. Memory test SHA-256: `759c6444f9bcd840af6256fdf93a50cc287dca669778d2d53238919830690f22`.

## Medians of three trials

| Suite / query / source | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| [TPCH Q1 baseline](tpch/summary.json) | 97.627 | 4.258 | 178.016 | 112.727 |
| [TPCH Q1 changed](tpch/summary.json) | 92.856 | 4.256 | 172.020 | 107.324 |
| [TPCH Q9 baseline](tpch/summary.json) | 683.505 | 4.003 | 805.656 | 741.281 |
| [TPCH Q9 changed](tpch/summary.json) | 693.951 | 3.999 | 820.441 | 754.793 |
| [TPCDS Q4 baseline](tpcds/summary.json) | 433.374 | 3.993 | 576.531 | 511.688 |
| [TPCDS Q4 changed](tpcds/summary.json) | 433.267 | 4.028 | 564.691 | 499.242 |
| [TPCDS Q76 baseline](tpcds/summary.json) | 142.901 | 3.954 | 225.488 | 159.816 |
| [TPCDS Q76 changed](tpcds/summary.json) | 148.874 | 3.938 | 231.840 | 165.770 |

## All memory trials

| Suite / query / source / trial | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| TPCH Q1 baseline / 0 | 97.627 | 4.247 | 178.016 | 112.727 |
| TPCH Q1 baseline / 1 | 101.486 | 4.258 | 185.473 | 119.867 |
| TPCH Q1 baseline / 2 | 91.398 | 4.263 | 170.453 | 104.840 |
| TPCH Q1 changed / 0 | 92.856 | 4.253 | 174.434 | 108.379 |
| TPCH Q1 changed / 1 | 93.250 | 4.265 | 172.020 | 107.324 |
| TPCH Q1 changed / 2 | 90.110 | 4.256 | 169.359 | 102.930 |
| TPCH Q9 baseline / 0 | 720.807 | 4.029 | 846.648 | 781.633 |
| TPCH Q9 baseline / 1 | 683.505 | 4.000 | 805.656 | 741.281 |
| TPCH Q9 baseline / 2 | 680.218 | 4.003 | 800.320 | 735.070 |
| TPCH Q9 changed / 0 | 693.951 | 4.006 | 820.441 | 754.793 |
| TPCH Q9 changed / 1 | 687.202 | 3.999 | 809.734 | 743.879 |
| TPCH Q9 changed / 2 | 698.779 | 3.968 | 822.273 | 756.906 |
| TPCDS Q4 baseline / 0 | 430.292 | 3.990 | 580.672 | 515.969 |
| TPCDS Q4 baseline / 1 | 433.374 | 4.000 | 536.699 | 471.461 |
| TPCDS Q4 baseline / 2 | 439.100 | 3.993 | 576.531 | 511.688 |
| TPCDS Q4 changed / 0 | 428.076 | 4.028 | 564.691 | 499.242 |
| TPCDS Q4 changed / 1 | 433.267 | 3.987 | 536.215 | 470.500 |
| TPCDS Q4 changed / 2 | 436.158 | 4.031 | 585.320 | 519.910 |
| TPCDS Q76 baseline / 0 | 142.901 | 3.954 | 225.309 | 159.816 |
| TPCDS Q76 baseline / 1 | 142.942 | 3.936 | 225.488 | 159.699 |
| TPCDS Q76 baseline / 2 | 141.952 | 3.976 | 225.598 | 160.016 |
| TPCDS Q76 changed / 0 | 149.409 | 3.938 | 233.270 | 167.020 |
| TPCDS Q76 changed / 1 | 144.975 | 3.956 | 228.781 | 162.020 |
| TPCDS Q76 changed / 2 | 148.874 | 3.937 | 231.840 | 165.770 |

## Primary CPU-profile cumulative allocation

TotalAlloc measures cumulative Go allocation during ExecuteQuery plus full fetch, rather than retained or peak memory. These are the three separate instrumented primary profile trials, not the memory-control processes.

| Suite / query / source | Median MiB | Trial 0 / 1 / 2 MiB |
|---|---:|---|
| [TPCH Q1 baseline](../profiles/tpch/q1-baseline/summary.json) | 1767.188 | 1767.204 / 1767.188 / 1767.093 |
| [TPCH Q1 changed](../profiles/tpch/q1-changed/summary.json) | 1495.936 | 1495.986 / 1495.863 / 1495.936 |
| [TPCH Q9 baseline](../profiles/tpch/q9-baseline/summary.json) | 2753.973 | 2753.973 / 2753.863 / 2754.579 |
| [TPCH Q9 changed](../profiles/tpch/q9-changed/summary.json) | 2754.071 | 2754.071 / 2753.846 / 2754.468 |
| [TPCDS Q4 baseline](../profiles/tpcds/q4-baseline/summary.json) | 4124.038 | 4123.647 / 4124.038 / 4124.070 |
| [TPCDS Q4 changed](../profiles/tpcds/q4-changed/summary.json) | 4123.907 | 4123.643 / 4124.095 / 4123.907 |
| [TPCDS Q76 baseline](../profiles/tpcds/q76-baseline/summary.json) | 1825.717 | 1825.717 / 1826.014 / 1825.496 |
| [TPCDS Q76 changed](../profiles/tpcds/q76-changed/summary.json) | 1825.766 | 1825.766 / 1826.169 / 1825.345 |

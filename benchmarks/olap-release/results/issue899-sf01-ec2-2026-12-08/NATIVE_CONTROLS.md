# Alternating-order native controls

Each selected query uses ABBAABBA source order on its same preloaded host, eight fresh client cases, one warm-up and three timed runs per Redis/DuckDB pair. All **256 additional outputs** validated (128 Redis, 128 reference). These supplement the primary four-product passes. Actual worker resources, source/library hashes, result artifacts, successful exits/no OOM and Software RAM 4x QPF/TLS/RESP3 pre/post readbacks were audited. No Go CPU/allocation/PING profilers.

| Suite/query | Baseline median of case medians | Changed | Time change |
|---|---:|---:|---:|
| tpch Q1 | 2.987931 | 2.837340 | -5.04% |
| tpch Q9 | 4.566314 | 4.537401 | -0.63% |
| tpcds Q4 | 5.237754 | 5.223731 | -0.27% |
| tpcds Q76 | 5.163194 | 5.151235 | -0.23% |

Balanced blocks on one host per suite do not establish randomized statistical significance. Nested samples are not independent hosts. Three timed samples per case and host/cache/scheduling variation limit broad claims.

## tpch Q1

[Summary](native-query-control/summary.json), [full records](native-query-control/records), [audit](native-query-control/audit.json).

| Case | Source | Redis timed seconds | Median |
|---|---|---|---:|
| 0 | baseline | 2.923877, 2.990771, 2.987212 | 2.987212 |
| 1 | changed | 2.848915, 2.816985, 2.860768 | 2.848915 |
| 2 | changed | 2.767804, 2.803020, 2.819151 | 2.803020 |
| 3 | baseline | 2.942568, 3.065751, 2.988651 | 2.988651 |
| 4 | baseline | 2.965092, 2.993745, 2.991798 | 2.991798 |
| 5 | changed | 2.857792, 2.875714, 2.860254 | 2.860254 |
| 6 | changed | 2.836199, 2.825765, 2.800480 | 2.825765 |
| 7 | baseline | 3.005608, 2.913228, 2.982588 | 2.982588 |

## tpch Q9

[Summary](native-tpch-q9/summary.json), [full records](native-tpch-q9/records), [audit](native-tpch-q9/audit.json).

| Case | Source | Redis timed seconds | Median |
|---|---|---|---:|
| 0 | baseline | 4.598326, 4.588021, 4.642666 | 4.598326 |
| 1 | changed | 4.539033, 4.593274, 4.516015 | 4.539033 |
| 2 | changed | 4.499439, 4.574471, 4.509980 | 4.509980 |
| 3 | baseline | 4.558868, 4.555725, 4.543212 | 4.555725 |
| 4 | baseline | 4.528686, 4.542752, 4.526851 | 4.528686 |
| 5 | changed | 4.535769, 4.552036, 4.532179 | 4.535769 |
| 6 | changed | 4.605950, 4.538026, 4.546940 | 4.546940 |
| 7 | baseline | 4.576904, 4.556299, 4.594029 | 4.576904 |

## tpcds Q4

[Summary](native-tpcds-q4/summary.json), [full records](native-tpcds-q4/records), [audit](native-tpcds-q4/audit.json).

| Case | Source | Redis timed seconds | Median |
|---|---|---|---:|
| 0 | baseline | 5.211454, 5.197493, 5.233421 | 5.211454 |
| 1 | changed | 5.168185, 5.218906, 5.242502 | 5.218906 |
| 2 | changed | 5.260668, 5.234778, 5.217426 | 5.234778 |
| 3 | baseline | 5.276785, 5.252481, 5.239170 | 5.252481 |
| 4 | baseline | 5.299319, 5.212648, 5.250046 | 5.250046 |
| 5 | changed | 5.252413, 5.204661, 5.228557 | 5.228557 |
| 6 | changed | 5.224620, 5.193557, 5.216492 | 5.216492 |
| 7 | baseline | 5.269598, 5.214443, 5.225463 | 5.225463 |

## tpcds Q76

[Summary](native-tpcds-q76/summary.json), [full records](native-tpcds-q76/records), [audit](native-tpcds-q76/audit.json).

| Case | Source | Redis timed seconds | Median |
|---|---|---|---:|
| 0 | baseline | 5.176013, 5.206440, 5.158549 | 5.176013 |
| 1 | changed | 5.154491, 5.119824, 5.191683 | 5.154491 |
| 2 | changed | 5.148811, 5.142427, 5.147978 | 5.147978 |
| 3 | baseline | 5.164946, 5.170613, 5.203700 | 5.170613 |
| 4 | baseline | 5.149420, 5.155775, 5.183820 | 5.155775 |
| 5 | changed | 5.163383, 5.168159, 5.143256 | 5.163383 |
| 6 | changed | 5.147455, 5.142665, 5.133974 | 5.142665 |
| 7 | baseline | 5.150087, 5.197812, 5.153925 | 5.153925 |

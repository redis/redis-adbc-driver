# Arrow module compute on EC2 at SF 0.1

The three suites ran in parallel on separate private ARM64 m7g.2xlarge EC2 hosts. Each host ran Redis Software 8.8 with 4× query-performance scaling and the direct RESP3 Arrow driver backend. The run enabled Arrow module compute, used buffered ADBC results, and set the separate Redis Query Engine aggregate pushdown option to `none` to match the prior comparison runs.

The run used the pinned driver and Arrow module 0.9 revisions recorded in each suite's environment and postflight evidence. [Driver PR #944](https://github.com/redis/redis-adbc-driver/pull/944) · [Batching PR #945](https://github.com/redis/redis-adbc-driver/pull/945) · [Arrow module PR #7](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/7)

The benchmarked driver tree matches the merged batching PR at `b7fa9ce7`. The module tree matches its merged PR at `8e356330`.

## Validation method

Each query uses one warm-up and three timed complete fetches; source preparation, loading and independent result validation stay outside timing. Validation compares full multisets with duplicates/NULLs preserved and numeric relative tolerance 1e-7, absolute 1e-6; output ordering/exact Arrow types are not asserted.

Per-suite metadata/environment files record actual revisions, resource profiles, versions and Software settings. SQL/source manifests and result-file digests are retained. Native DuckDB is embedded; profiles are not equal-cost comparisons. These are informal query comparisons, not official TPC scores.

The original query text and execution evidence are available for [TPC-H](tpch/), [TPC-DS](tpcds/), and [SSB](ssb/). The [machine-readable summary](summary.json) includes all three suites.

## Full-suite latency

Times are sums of per-query complete-fetch medians across three timed runs. Each comparison includes queries with identical SQL, matching row counts and successful DuckDB validation on both sides. One warm-up per query was validated and excluded from the timings. The comparison uses the native control and the preceding Arrow 0.8 run on earlier EC2 fleets with the same instance type and settings.

| Suite | Validated | Matched vs native | Native | Compute enabled | Change | Matched vs prior Arrow | Prior Arrow | Compute enabled | Change |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| TPC-H | 22/22 | 22 | 21.846 s | 23.068 s | +5.6% | 22 | 23.388 s | 23.068 s | -1.4% |
| TPC-DS | 99/99 | 99 | 78.601 s | 72.139 s | -8.2% | 99 | 85.387 s | 72.139 s | -15.5% |
| SSB | 13/13 | 13 | 1.922 s | 2.030 s | +5.6% | 13 | 2.232 s | 2.030 s | -9.0% |

## Target queries

| Query | Rows | Native | Previous Arrow | First pushdown pass | Batched Arrow | HASHFILTER pages | Semijoin pages | Join pages | Grouped pages |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| TPC-DS Q72 | 49 | 2.093 s | 4.398 s | 4.361 s | 4.113 s | 956 | 948 | 0 | 0 |
| TPC-DS Q14 | 100 | 3.545 s | 4.746 s | 6.206 s | 3.861 s | 3840 | 3788 | 0 | 0 |
| TPC-DS Q23 | 1 | 2.863 s | 4.064 s | 5.262 s | 3.608 s | 2284 | 2276 | 0 | 0 |
| TPC-DS Q76 | 100 | 4.916 s | 5.755 s | 3.203 s | 2.783 s | 1972 | 1972 | 0 | 0 |
| SSB Q4.1 | 35 | 0.538 s | 0.578 s | 0.447 s | 0.472 s | 0 | 0 | 80 | 80 |
| SSB Q2.2 | 56 | 0.169 s | 0.223 s | 0.219 s | 0.229 s | 0 | 0 | 8 | 8 |
| SSB Q3.1 | 150 | 0.427 s | 0.522 s | 0.423 s | 0.444 s | 12 | 0 | 108 | 108 |
| SSB Q3.2 | 343 | 0.051 s | 0.090 s | 0.079 s | 0.080 s | 12 | 0 | 8 | 8 |

Page counts sum the warm-up and three timed repetitions. Operators can share a response page.

### Effect of batching

| Suite | Query | First pass wire batches | Batched wire batches | First pass IPC | Batched IPC |
|---|---:|---:|---:|---:|---:|
| TPC-H | 5 | 2,765 | 563 | 27.78 MiB | 25.02 MiB |
| TPC-H | 10 | 2,365 | 155 | 11.67 MiB | 9.15 MiB |
| TPC-DS | 72 | 1,564 | 638 | 46.88 MiB | 45.91 MiB |
| TPC-DS | 14 | 3,927 | 426 | 93.24 MiB | 90.05 MiB |
| TPC-DS | 23 | 3,076 | 973 | 96.58 MiB | 94.43 MiB |
| TPC-DS | 76 | 1,039 | 656 | 34.22 MiB | 34.22 MiB |
| SSB | 4.1 | 18 | 18 | 1.51 MiB | 1.51 MiB |
| SSB | 2.2 | 14 | 14 | 2.99 MiB | 2.99 MiB |
| SSB | 3.1 | 19 | 17 | 0.61 MiB | 0.61 MiB |
| SSB | 3.2 | 6 | 4 | 0.33 MiB | 0.33 MiB |

### Historical baselines

The December 8 native release benchmark and first Arrow IPC run are included for continuity. The table uses independently validated matching SQL from each baseline.

| Suite | December 8 native | Change | First Arrow IPC | Change |
|---|---:|---:|---:|---:|
| TPC-H | 23.878 s (22 queries) | -3.4% | 25.321 s (22 queries) | -8.9% |
| TPC-DS | 78.221 s (99 queries) | -7.8% | 88.615 s (96 queries) | -18.6% |
| SSB | 2.029 s (13 queries) | +0.1% | 2.234 s (13 queries) | -9.2% |

[December 8 native release benchmark](https://github.com/redis/redis-adbc-driver/blob/main/benchmarks/olap-release/results/main906-sf01-ec2-2026-12-08/README.md)

## Verified server-side execution

The worker read back the Arrow backend from the ADBC connection. Postflight evidence confirms the loaded module and registration of `ARROW.HASHCOMPUTE`, `ARROW.HASHAGGREGATE`, `ARROW.HASHAGGREGATE.BULK`, and `ARROW.HASHFILTER`. A query counts toward compute coverage when the driver consumed a response from a module compute command in every execution, including warm-up. A fetch-only `ARROW.HMGET` response counts toward Arrow module scan coverage. A query with compute can still perform other operations in the driver. Operation columns count response pages and can overlap.

| Suite | Arrow-module queries | Module-compute queries | Compute pages | Projection | Filter | Reduction | Join | Fixed-point | Grouped |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| TPC-H | 22 | 16 | 8264 | 0 | 8248 | 2640 | 0 | 2640 | 2456 |
| TPC-DS | 96 | 91 | 36883 | 0 | 36587 | 296 | 296 | 296 | 296 |
| SSB | 13 | 12 | 356 | 0 | 104 | 252 | 252 | 252 | 252 |

TPC-DS queries 24, 44, 93 validated as empty results and recorded zero Arrow module response pages.

### Queries with module compute

- TPC-H exercised module compute in 1, 2, 3, 5, 6, 7, 8, 9, 10, 11, 15, 16, 17, 18, 19, 21. The matched compute subset changed +5.5% vs native and -1.7% vs previous direct Arrow.
- TPC-DS exercised module compute in 1, 2, 3, 4, 5, 6, 7, 8, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 25, 26, 27, 28, 29, 30, 31, 33, 34, 35, 36, 38, 39, 40, 41, 42, 43, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 60, 61, 62, 63, 64, 65, 66, 67, 68, 69, 70, 71, 72, 73, 74, 75, 76, 77, 78, 79, 80, 81, 83, 84, 85, 86, 87, 88, 89, 90, 91, 92, 95, 96, 97, 98, 99. The matched compute subset changed -9.6% vs native and -16.0% vs previous direct Arrow.
- SSB exercised module compute in 1.1, 1.2, 1.3, 2.1, 2.2, 2.3, 3.1, 3.2, 3.3, 4.1, 4.2, 4.3. The matched compute subset changed +5.4% vs native and -9.3% vs previous direct Arrow.

| Suite | Query | Server operations | Compute input rows | Partial output rows | Native | Previous Arrow | Current Arrow |
|---|---:|---|---:|---:|---:|---:|---:|
| TPC-H | 1 | filter, grouped fixed-point reduction | 2,402,288 | 9,380 | 2.808 s | 2.685 s | 2.726 s |
| TPC-H | 2 | filter | 1,852 | 1,852 | 0.123 s | 0.159 s | 0.172 s |
| TPC-H | 3 | filter | 60,896 | 60,896 | 2.085 s | 2.519 s | 2.622 s |
| TPC-H | 5 | filter | 2,402,288 | 17,056 | 2.093 s | 2.896 s | 2.812 s |
| TPC-H | 6 | filter, fixed-point reduction | 46,472 | 184 | 0.149 s | 0.130 s | 0.131 s |
| TPC-H | 7 | filter | 114,632 | 114,632 | 0.591 s | 0.418 s | 0.366 s |
| TPC-H | 8 | filter | 65,536 | 65,536 | 0.568 s | 0.341 s | 0.363 s |
| TPC-H | 9 | filter | 128,640 | 128,640 | 2.849 s | 1.945 s | 1.976 s |
| TPC-H | 10 | filter | 2,462,288 | 151,048 | 1.901 s | 2.597 s | 2.561 s |
| TPC-H | 11 | filter | 32,000 | 32,000 | 0.180 s | 0.174 s | 0.164 s |
| TPC-H | 15 | filter, grouped fixed-point reduction | 91,320 | 57,684 | 0.150 s | 0.207 s | 0.211 s |
| TPC-H | 16 | filter | 320,000 | 46,576 | 0.722 s | 0.794 s | 0.427 s |
| TPC-H | 17 | filter | 2,220 | 2,220 | 0.023 s | 0.023 s | 0.028 s |
| TPC-H | 18 | filter, grouped fixed-point reduction | 16,524 | 4,196 | 2.582 s | 2.989 s | 2.993 s |
| TPC-H | 19 | filter | 5,728 | 5,728 | 0.049 s | 0.047 s | 0.047 s |
| TPC-H | 21 | filter | 112,644 | 112,644 | 1.198 s | 1.481 s | 1.470 s |
| TPC-DS | 1 | filter | 41,464 | 15,352 | 0.219 s | 0.227 s | 0.451 s |
| TPC-DS | 2 | filter | 2,920 | 2,920 | 3.645 s | 3.910 s | 3.862 s |
| TPC-DS | 3 | filter, join, grouped fixed-point reduction | 27,940 | 24,080 | 0.077 s | 0.083 s | 0.076 s |
| TPC-DS | 4 | filter | 954,200 | 782,532 | 5.894 s | 4.275 s | 3.741 s |
| TPC-DS | 5 | filter | 14,156 | 14,028 | 0.199 s | 0.205 s | 0.199 s |
| TPC-DS | 6 | filter | 52,556 | 52,556 | 0.287 s | 0.303 s | 0.265 s |
| TPC-DS | 7 | filter, join, grouped fixed-point reduction | 4,312 | 3,384 | 0.778 s | 0.099 s | 0.092 s |
| TPC-DS | 8 | filter | 19,036 | 19,036 | 0.135 s | 0.150 s | 0.192 s |
| TPC-DS | 10 | filter | 67,660 | 67,660 | 0.330 s | 0.348 s | 0.304 s |
| TPC-DS | 11 | filter | 726,476 | 554,808 | 2.887 s | 2.402 s | 2.041 s |
| TPC-DS | 12 | filter | 784 | 784 | 0.032 s | 0.030 s | 0.029 s |
| TPC-DS | 13 | filter | 12,064 | 12,064 | 1.727 s | 0.823 s | 0.784 s |
| TPC-DS | 14 | filter | 3,833,336 | 2,266,472 | 3.545 s | 4.746 s | 3.861 s |
| TPC-DS | 15 | filter | 20,232 | 20,232 | 0.164 s | 0.168 s | 0.157 s |
| TPC-DS | 16 | filter | 944 | 944 | 0.049 s | 0.049 s | 0.048 s |
| TPC-DS | 17 | filter | 16,052 | 28 | 0.267 s | 0.187 s | 0.168 s |
| TPC-DS | 18 | filter | 16,352 | 16,352 | 0.284 s | 0.291 s | 0.277 s |
| TPC-DS | 19 | filter | 1,252 | 1,252 | 0.042 s | 0.041 s | 0.045 s |
| TPC-DS | 20 | filter | 1,644 | 1,644 | 0.035 s | 0.033 s | 0.033 s |
| TPC-DS | 21 | filter | 1,656 | 1,656 | 0.026 s | 0.025 s | 0.024 s |
| TPC-DS | 22 | filter | 941,064 | 188,664 | 0.860 s | 1.098 s | 0.900 s |
| TPC-DS | 23 | filter | 2,307,952 | 1,329,320 | 2.863 s | 4.064 s | 3.608 s |
| TPC-DS | 25 | filter | 11,768 | 1,852 | 0.240 s | 0.142 s | 0.128 s |
| TPC-DS | 26 | filter | 2,700 | 2,700 | 0.610 s | 0.095 s | 0.093 s |
| TPC-DS | 27 | filter | 4,616 | 4,616 | 1.108 s | 0.119 s | 0.118 s |
| TPC-DS | 28 | filter | 79,560 | 79,560 | 0.322 s | 0.350 s | 0.328 s |
| TPC-DS | 29 | filter | 24,408 | 644 | 0.523 s | 0.194 s | 0.168 s |
| TPC-DS | 30 | filter | 23,512 | 8,184 | 0.125 s | 0.126 s | 0.093 s |
| TPC-DS | 31 | filter, join, grouped fixed-point reduction | 228,332 | 165,568 | 0.579 s | 0.642 s | 0.875 s |
| TPC-DS | 33 | filter | 3,492 | 2,824 | 0.158 s | 0.173 s | 0.174 s |
| TPC-DS | 34 | filter | 29,444 | 29,444 | 0.867 s | 0.143 s | 0.139 s |
| TPC-DS | 35 | filter | 228,707 | 228,707 | 1.463 s | 1.732 s | 1.574 s |
| TPC-DS | 36 | filter, join, grouped fixed-point reduction | 218,124 | 22,568 | 0.783 s | 0.841 s | 0.539 s |
| TPC-DS | 38 | filter | 2,019,404 | 398,652 | 1.788 s | 2.361 s | 1.706 s |
| TPC-DS | 39 | filter | 29,036 | 29,036 | 0.192 s | 0.188 s | 0.181 s |
| TPC-DS | 40 | filter | 560 | 560 | 0.162 s | 0.175 s | 0.167 s |
| TPC-DS | 41 | filter | 156 | 156 | 0.019 s | 0.023 s | 0.023 s |
| TPC-DS | 42 | filter, join, grouped fixed-point reduction | 660 | 228 | 0.014 s | 0.012 s | 0.014 s |
| TPC-DS | 43 | filter | 219,224 | 219,224 | 0.792 s | 0.859 s | 0.730 s |
| TPC-DS | 45 | filter | 10,356 | 10,356 | 0.115 s | 0.120 s | 0.115 s |
| TPC-DS | 46 | filter | 54,352 | 54,096 | 1.166 s | 0.345 s | 0.331 s |
| TPC-DS | 47 | filter | 1,153,856 | 261,588 | 1.106 s | 1.451 s | 1.206 s |
| TPC-DS | 48 | filter | 65,368 | 65,368 | 1.505 s | 1.033 s | 0.959 s |
| TPC-DS | 49 | filter | 400 | 396 | 0.038 s | 0.037 s | 0.038 s |
| TPC-DS | 50 | filter | 3,184 | 3,184 | 0.196 s | 0.274 s | 0.266 s |
| TPC-DS | 51 | filter | 512,148 | 512,004 | 2.074 s | 2.204 s | 1.677 s |
| TPC-DS | 52 | filter, join, grouped fixed-point reduction | 660 | 256 | 0.014 s | 0.012 s | 0.013 s |
| TPC-DS | 53 | filter | 7,660 | 7,660 | 0.060 s | 0.061 s | 0.053 s |
| TPC-DS | 54 | filter | 1,116 | 1,116 | 0.143 s | 0.155 s | 0.152 s |
| TPC-DS | 55 | filter, join, grouped fixed-point reduction | 1,224 | 344 | 0.015 s | 0.015 s | 0.014 s |
| TPC-DS | 56 | filter | 772 | 696 | 0.095 s | 0.123 s | 0.124 s |
| TPC-DS | 57 | filter | 574,628 | 138,644 | 0.672 s | 0.837 s | 0.742 s |
| TPC-DS | 58 | filter | 13,172 | 13,172 | 0.129 s | 0.138 s | 0.136 s |
| TPC-DS | 59 | filter | 2,920 | 2,920 | 1.933 s | 1.984 s | 1.975 s |
| TPC-DS | 60 | filter | 4,532 | 3,732 | 0.144 s | 0.168 s | 0.164 s |
| TPC-DS | 61 | filter | 82,228 | 31,396 | 0.291 s | 0.348 s | 0.236 s |
| TPC-DS | 62 | filter | 287,992 | 59,284 | 0.389 s | 0.443 s | 0.362 s |
| TPC-DS | 63 | filter | 7,660 | 7,660 | 0.061 s | 0.062 s | 0.054 s |
| TPC-DS | 64 | filter | 701,992 | 140,248 | 2.485 s | 3.342 s | 3.329 s |
| TPC-DS | 65 | filter | 2,310,632 | 444,904 | 1.577 s | 2.259 s | 1.544 s |
| TPC-DS | 66 | filter | 711,212 | 464,508 | 0.508 s | 0.715 s | 0.562 s |
| TPC-DS | 67 | filter | 1,155,320 | 219,224 | 2.698 s | 2.990 s | 2.658 s |
| TPC-DS | 68 | filter | 11,444 | 11,360 | 0.255 s | 0.155 s | 0.149 s |
| TPC-DS | 69 | filter | 55,972 | 55,972 | 0.307 s | 0.325 s | 0.285 s |
| TPC-DS | 70 | filter | 2,310,640 | 438,448 | 1.781 s | 2.399 s | 1.668 s |
| TPC-DS | 71 | filter | 55,308 | 55,308 | 0.268 s | 0.282 s | 0.252 s |
| TPC-DS | 72 | filter | 962,588 | 213,788 | 2.093 s | 4.398 s | 4.113 s |
| TPC-DS | 73 | filter | 13,380 | 13,380 | 0.158 s | 0.079 s | 0.071 s |
| TPC-DS | 74 | filter | 1,440,384 | 554,808 | 1.306 s | 1.673 s | 1.284 s |
| TPC-DS | 75 | filter | 217,904 | 217,904 | 2.333 s | 2.680 s | 2.471 s |
| TPC-DS | 76 | filter | 2,015,012 | 55,184 | 4.916 s | 5.755 s | 2.783 s |
| TPC-DS | 77 | filter | 184,232 | 184,228 | 0.712 s | 0.781 s | 0.681 s |
| TPC-DS | 78 | filter | 2,019,404 | 398,652 | 2.828 s | 3.548 s | 2.807 s |
| TPC-DS | 79 | filter | 38,288 | 38,288 | 0.392 s | 0.232 s | 0.222 s |
| TPC-DS | 80 | filter | 2,712 | 2,712 | 0.663 s | 0.722 s | 0.702 s |
| TPC-DS | 81 | filter | 23,516 | 11,976 | 0.172 s | 0.174 s | 0.146 s |
| TPC-DS | 83 | filter | 200,976 | 200,976 | 0.648 s | 0.701 s | 0.472 s |
| TPC-DS | 84 | filter | 5,880 | 5,880 | 0.436 s | 0.469 s | 0.464 s |
| TPC-DS | 85 | filter | 40,396 | 7,500 | 0.238 s | 0.244 s | 0.192 s |
| TPC-DS | 86 | filter | 287,992 | 59,052 | 0.290 s | 0.349 s | 0.293 s |
| TPC-DS | 87 | filter | 2,019,404 | 398,652 | 1.795 s | 2.367 s | 1.719 s |
| TPC-DS | 88 | filter | 57,600 | 57,600 | 0.373 s | 0.395 s | 0.357 s |
| TPC-DS | 89 | filter | 16,484 | 16,484 | 0.092 s | 0.097 s | 0.083 s |
| TPC-DS | 90 | filter | 63,360 | 63,360 | 0.144 s | 0.156 s | 0.123 s |
| TPC-DS | 91 | filter | 1,776 | 1,776 | 0.036 s | 0.037 s | 0.039 s |
| TPC-DS | 92 | filter | 4 | 4 | 0.013 s | 0.011 s | 0.014 s |
| TPC-DS | 95 | filter | 286,528 | 286,528 | 0.727 s | 0.853 s | 0.863 s |
| TPC-DS | 96 | filter | 20,160 | 20,160 | 0.033 s | 0.035 s | 0.053 s |
| TPC-DS | 97 | filter | 1,731,412 | 339,600 | 1.607 s | 2.136 s | 1.592 s |
| TPC-DS | 98 | filter | 3,004 | 3,004 | 0.050 s | 0.050 s | 0.046 s |
| TPC-DS | 99 | filter | 576,092 | 114,984 | 0.719 s | 0.846 s | 0.682 s |
| SSB | 1.1 | filter | 47,836 | 47,836 | 0.225 s | 0.242 s | 0.240 s |
| SSB | 1.2 | filter | 1,876 | 1,876 | 0.022 s | 0.023 s | 0.029 s |
| SSB | 1.3 | filter | 216 | 216 | 0.010 s | 0.009 s | 0.014 s |
| SSB | 2.1 | join, grouped fixed-point reduction | 15,512 | 4,244 | 0.104 s | 0.122 s | 0.105 s |
| SSB | 2.2 | join, grouped fixed-point reduction | 4,448 | 384 | 0.169 s | 0.223 s | 0.229 s |
| SSB | 2.3 | join, grouped fixed-point reduction | 216 | 28 | 0.031 s | 0.036 s | 0.045 s |
| SSB | 3.1 | filter, join, grouped fixed-point reduction | 117,060 | 24,896 | 0.427 s | 0.522 s | 0.444 s |
| SSB | 3.2 | filter, join, grouped fixed-point reduction | 12,920 | 10,188 | 0.051 s | 0.090 s | 0.080 s |
| SSB | 3.3 | filter, join, grouped fixed-point reduction | 8,832 | 8,812 | 0.026 s | 0.039 s | 0.038 s |
| SSB | 4.1 | join, grouped fixed-point reduction | 79,408 | 2,796 | 0.538 s | 0.578 s | 0.472 s |
| SSB | 4.2 | join, grouped fixed-point reduction | 19,028 | 1,936 | 0.243 s | 0.266 s | 0.259 s |
| SSB | 4.3 | join, grouped fixed-point reduction | 260 | 256 | 0.067 s | 0.073 s | 0.060 s |

Compute row counts sum all four validated executions, including the warm-up.

### Selected query scan work

Read counts add ordinary Arrow rows and inputs to the compute command. They include repeated reads and exclude candidates eliminated before reaching either module scan path.

| Suite | Query | Previous Arrow input rows | Current input rows | Previous Arrow IPC | Current IPC | Previous wire batches | Current wire batches |
|---|---:|---:|---:|---:|---:|---:|---:|
| TPC-H | 1 | 600,572 | 600,572 | 1.90 MiB | 1.90 MiB | 294 | 294 |
| TPC-H | 3 | 618,907 | 618,907 | 96.85 MiB | 96.85 MiB | 1,301 | 1,458 |
| TPC-H | 5 | 765,803 | 765,803 | 117.03 MiB | 25.02 MiB | 1,643 | 563 |
| TPC-H | 6 | 11,618 | 11,618 | 0.03 MiB | 0.03 MiB | 6 | 6 |
| TPC-H | 9 | 283,185 | 283,185 | 40.38 MiB | 40.35 MiB | 529 | 554 |
| TPC-H | 10 | 621,274 | 621,274 | 97.33 MiB | 9.15 MiB | 1,294 | 155 |
| TPC-DS | 14 | 1,042,504 | 1,042,504 | 146.49 MiB | 90.05 MiB | 2,743 | 426 |
| TPC-DS | 23 | 910,174 | 910,174 | 130.83 MiB | 94.43 MiB | 2,482 | 973 |
| TPC-DS | 72 | 523,594 | 523,594 | 73.82 MiB | 45.91 MiB | 1,110 | 638 |
| TPC-DS | 76 | 728,300 | 728,300 | 106.70 MiB | 34.22 MiB | 704 | 656 |
| SSB | 2.2 | 23,718 | 23,718 | 3.16 MiB | 2.99 MiB | 14 | 14 |
| SSB | 3.1 | 29,928 | 29,928 | 4.48 MiB | 0.61 MiB | 18 | 17 |
| SSB | 3.2 | 3,364 | 3,364 | 0.46 MiB | 0.33 MiB | 5 | 4 |
| SSB | 4.1 | 31,056 | 31,056 | 4.83 MiB | 1.51 MiB | 18 | 18 |

### Verified planner changes

- TPC-H Q1 returned 2348 grouped compute pages across all validated executions, including bulk pages [587, 587, 587, 587].
- TPC-DS Q9 recorded source scans [1, 1, 1, 1] and compatible lane counts [15, 15, 15, 15].
- TPC-DS Q4 recorded accepted shared CTE pushes [1, 1, 1, 1].

### Timed profile counters

Times below are medians of the three timed observations for each individual counter. Request time includes server execution, transport, and work performed while reading replies. Cohort read time includes module requests and IPC decode.

| Query | Candidate or directory read | Group merge | Cohort read | Cohort evaluation | Module request | IPC decode |
|---|---:|---:|---:|---:|---:|---:|
| TPC-H Q1 | 0.311 s | 0.009 s | 0.000 s | 0.000 s | 2.012 s | 0.024 s |
| TPC-DS Q9 | 0.000 s | 0.000 s | 1.263 s | 1.169 s | 0.674 s | 0.069 s |

### Same-host controls

These paired samples use the current driver and the same loaded database after the suite. The first run is excluded. Both timed runs are complete fetches validated against DuckDB.

| Suite | Query | Native | Arrow compute off | Arrow compute on |
|---|---:|---:|---:|---:|
| TPC-H | 1 | 2.869 s | 3.060 s | 2.812 s |
| TPC-H | 6 | 0.160 s | 0.171 s | 0.140 s |
| TPC-H | 9 | 1.650 s | 1.846 s | 1.958 s |
| TPC-DS | 72 | 3.790 s | 4.084 s | 4.065 s |
| TPC-DS | 14 | 3.747 s | 4.514 s | 3.903 s |
| TPC-DS | 23 | 3.223 s | 3.900 s | 3.636 s |
| TPC-DS | 76 | 4.899 s | 5.542 s | 2.781 s |
| SSB | 4.1 | 0.570 s | 0.620 s | 0.481 s |
| SSB | 2.2 | 0.187 s | 0.238 s | 0.240 s |
| SSB | 3.1 | 0.498 s | 0.559 s | 0.457 s |
| SSB | 3.2 | 0.098 s | 0.104 s | 0.089 s |

### Positive controls on EC2

- Filter projection matched DuckDB with 20 result rows and 1 filter page, 1 projection page.
- Scalar reduction matched DuckDB with 1 result row and 4 filter pages, 4 reduction pages.
- Inner equijoin matched DuckDB with 255 result rows and 5 join pages, 5 projection pages.

### TPC-DS Q24

Official result counts were 0 on DuckDB, 0 on native, 0 on Arrow. The pre-color CTE produced 0 rows. The query variant using market 2 and color `black` returned 1 on DuckDB, 1 on native, 1 on Arrow, with both Redis backends matching DuckDB. [Q24 evidence](q24_check.json)

## Cleanup

All three instances terminated. AWS reported 1 associated EBS volumes with status deleting at teardown verification.

[Per-query comparison and operator counts](compute-comparison.json)

[AWS compute controls](compute_control.json)

[Individual query results](RESULTS.md)

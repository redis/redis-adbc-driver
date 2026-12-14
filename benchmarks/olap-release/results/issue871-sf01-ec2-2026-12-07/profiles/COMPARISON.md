# Isolated HASH transport controls

Same compiled driver/test binary per query; explicit option false then true. Three instrumented executions each.
All six typed result multisets match per query. These are attribution profiles, not primary native benchmark timings.

| Query | Go elapsed s/query, legacy/batch | Client commands, legacy/batch | Pipeline dispatches, legacy/batch | Server CPU s/3 runs, legacy/batch | Go allocated GB, legacy/batch | PING p99 ms, legacy/batch |
|---|---:|---:|---:|---:|---:|---:|
| TPC-H Q1 | 3.867 / 5.792 | 591,973 / 4,856 | 602 / 602 | 15.596 / 24.067 | 2.202 / 2.204 | 16.219 / 9.871 |
| TPC-H Q9 | 5.270 / 8.791 | 858,181 / 13,267 | 6,536 / 6,536 | 15.496 / 28.972 | 2.895 / 2.869 | 3.713 / 1.845 |
| TPC-DS Q4 | 8.907 / 10.348 | 757,548 / 10,568 | 4,712 / 4,712 | 15.498 / 26.250 | 4.398 / 4.380 | 3.742 / 1.952 |
| TPC-DS Q76 | 9.051 / 12.219 | 730,167 / 7,659 | 2,245 / 2,245 | 15.789 / 26.389 | 2.256 / 2.258 | 1.409 / 2.683 |

Elapsed time, allocations and p99 are medians across the three per-run values. Server CPU brackets the whole three-run process,
including connection/test setup, profiling and a separate PING connection. PING p99 includes network and client scheduling;
the sample counts and every per-run percentile remain in the JSON. Pipeline dispatch counts are not packet RTTs.
The 10 ms probe drops missed ticks rather than queuing them. These are not controlled-load tail-latency SLO measurements.
CPU/4096-byte allocation sampling and diagnostics perturb these profiles. Native C Arrow timings remain in the suite reports.
No claim of statistical significance or universal improvement follows from this ordered pair.

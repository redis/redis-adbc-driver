# Managed raw RESP revision profiles

Three instrumented executions per revision and query; all six exact typed result multisets and row counts match per query.
HASH batching uses its disabled default. Test, query and client resource settings match within each pair.
These use different driver source binaries; CPU/allocation differences include the full revision change.
They are attribution profiles, not primary native benchmark timings.

| Query | Go elapsed s, baseline / changed | Client CPU s, baseline / changed | Server CPU s/3 runs, baseline / changed | Allocated GB, baseline / changed | Allocated bytes reduction | Allocations reduction | PING p99 ms, baseline / changed |
|---|---:|---:|---:|---:|---:|---:|---:|
| TPC-H Q1 | 3.825 / 3.737 | 9.343 / 7.851 | 16.187 / 15.887 | 2.202 / 1.853 | 15.86% | 11.41% | 15.796 / 16.666 |
| TPC-H Q9 | 5.278 / 5.267 | 12.779 / 12.742 | 15.595 / 15.603 | 2.896 / 2.888 | 0.27% | 0.39% | 3.821 / 5.852 |
| TPC-DS Q4 | 9.043 / 8.718 | 19.009 / 18.490 | 15.798 / 15.563 | 4.398 / 4.324 | 1.68% | 1.98% | 3.592 / 3.071 |
| TPC-DS Q76 | 9.194 / 8.389 | 11.145 / 9.607 | 16.142 / 16.090 | 2.256 / 1.914 | 15.14% | 12.06% | 2.222 / 1.071 |

Elapsed time, client CPU, allocations and PING percentiles are medians of the three per-run values. Positive reductions mean lower measured values.
Server CPU brackets the complete three-run process, including connection/test setup, profiling and a separate PING connection.
PING percentiles include network and client scheduling; these are not controlled-load tail-latency SLO measurements.
The probe drops missed ticks rather than queuing them. Pipeline dispatch counts are not packet RTTs.
CPU and allocation sampling plus diagnostics perturb these profiles; native C Arrow timings remain in the suite reports.
Binary identity is fixed per revision within each suite; cross-host build paths can produce distinct binaries across suites.
Metric medians, binary/source identities, sample counts and error counts are in revision-comparison.json; per-run measurements remain in each summary.json.
No claim of statistical significance or universal improvement follows from these ordered revision pairs.

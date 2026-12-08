# Driver revision profiles

Three instrumented executions per revision and query; all six exact typed result multisets and row counts match per query.
HASH batching uses its disabled default. Test, query and client resource settings match within each pair.
These use different driver source binaries; CPU/allocation differences include the full revision change.
They are attribution profiles, not primary native benchmark timings.

| Query | Go elapsed s, baseline / changed | Client CPU s, baseline / changed | Server CPU s/3 runs, baseline / changed | Allocated GB, baseline / changed | Allocated bytes reduction | Allocations reduction | PING p99 ms, baseline / changed |
|---|---:|---:|---:|---:|---:|---:|---:|
| TPC-H Q1 | 3.553 / 3.510 | 7.310 / 6.766 | 16.010 / 15.854 | 1.569 / 1.476 | 5.92% | 11.78% | 14.280 / 13.084 |
| TPC-H Q9 | 4.902 / 4.909 | 11.627 / 11.516 | 15.336 / 15.440 | 2.532 / 2.531 | 0.05% | 0.35% | 4.161 / 3.971 |
| TPC-DS Q4 | 8.457 / 8.475 | 17.157 / 16.903 | 15.516 / 15.463 | 3.984 / 3.942 | 1.05% | 1.72% | 2.603 / 2.652 |
| TPC-DS Q76 | 6.789 / 6.791 | 7.200 / 6.912 | 15.378 / 15.262 | 1.310 / 1.255 | 4.18% | 9.25% | 0.863 / 0.915 |

Elapsed time, client CPU, allocations and PING percentiles are medians of the three per-run values. Positive reductions mean lower measured values.
Server CPU brackets the complete three-run process, including connection/test setup, profiling and a separate PING connection.
PING percentiles include network and client scheduling; these are not controlled-load tail-latency SLO measurements.
The probe drops missed ticks rather than queuing them. Pipeline dispatch counts are not packet RTTs.
CPU and allocation sampling plus diagnostics perturb these profiles; native C Arrow timings remain in the suite reports.
Binary identity is fixed per revision within each suite; cross-host build paths can produce distinct binaries across suites.
Metric medians, binary/source identities, sample counts and error counts are in revision-comparison.json; per-run measurements remain in each summary.json.
No claim of statistical significance or universal improvement follows from these ordered revision pairs.

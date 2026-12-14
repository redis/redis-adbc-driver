# Driver revision profiles

Three instrumented executions per revision and query; all six exact typed result multisets and row counts match per query.
HASH batching uses its disabled default. Test, query and client resource settings match within each pair.
These use different driver source binaries; CPU/allocation differences include the full revision change.
They are attribution profiles, not primary native benchmark timings.

| Query | Go elapsed s, baseline / changed | Client CPU s, baseline / changed | Server CPU s/3 runs, baseline / changed | Allocated GB, baseline / changed | Allocated bytes reduction | Allocations reduction | PING p99 ms, baseline / changed |
|---|---:|---:|---:|---:|---:|---:|---:|
| TPC-H Q1 | 3.220 / 2.883 | 5.576 / 4.478 | 15.785 / 15.485 | 1.111 / 0.701 | 36.86% | 44.98% | 11.942 / 7.106 |
| TPC-H Q9 | 4.956 / 4.935 | 11.613 / 11.645 | 15.580 / 15.402 | 2.530 / 2.530 | 0.00% | 0.00% | 4.454 / 4.450 |
| TPC-DS Q4 | 8.484 / 8.453 | 16.990 / 16.966 | 15.527 / 15.313 | 3.937 / 3.937 | 0.00% | 0.00% | 2.256 / 2.626 |
| TPC-DS Q76 | 6.791 / 6.767 | 6.926 / 6.904 | 15.213 / 15.276 | 1.243 / 1.243 | -0.00% | 0.00% | 0.750 / 1.245 |

Elapsed time, client CPU, allocations and PING percentiles are medians of the three per-run values. Positive reductions mean lower measured values.
Server CPU brackets the complete three-run process, including connection/test setup, profiling and a separate PING connection.
PING percentiles include network and client scheduling; these are not controlled-load tail-latency SLO measurements.
The probe drops missed ticks rather than queuing them. Pipeline dispatch counts are not packet RTTs.
CPU and allocation sampling plus diagnostics perturb these profiles; native C Arrow timings remain in the suite reports.
Binary identity is fixed per revision within each suite; cross-host build paths can produce distinct binaries across suites.
Metric medians, binary/source identities, sample counts and error counts are in revision-comparison.json; per-run measurements remain in each summary.json.
No claim of statistical significance or universal improvement follows from these ordered revision pairs.

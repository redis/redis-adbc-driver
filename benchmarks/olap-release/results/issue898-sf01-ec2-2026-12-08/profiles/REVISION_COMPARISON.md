# Driver revision profiles

Three instrumented executions per revision and query; all six exact typed result multisets and row counts match per query.
HASH batching uses its disabled default. Test, query and client resource settings match within each pair.
These use different driver source binaries; CPU/allocation differences include the full revision change.
They are attribution profiles, not primary native benchmark timings.

| Query | Go elapsed s, baseline / changed | Client CPU s, baseline / changed | Server CPU s/3 runs, baseline / changed | Allocated GB, baseline / changed | Allocated bytes reduction | Allocations reduction | PING p99 ms, baseline / changed |
|---|---:|---:|---:|---:|---:|---:|---:|
| TPC-H Q1 | 3.529 / 3.241 | 6.724 / 5.569 | 15.989 / 15.495 | 1.476 / 1.111 | 24.73% | 18.36% | 13.327 / 14.373 |
| TPC-H Q9 | 4.862 / 4.855 | 11.405 / 11.391 | 15.311 / 15.396 | 2.531 / 2.530 | 0.01% | 0.12% | 4.267 / 4.844 |
| TPC-DS Q4 | 8.479 / 8.520 | 17.043 / 17.015 | 15.588 / 15.448 | 3.941 / 3.937 | 0.11% | 0.58% | 2.348 / 2.461 |
| TPC-DS Q76 | 6.833 / 6.804 | 6.979 / 6.951 | 15.553 / 15.483 | 1.255 / 1.243 | 1.00% | 5.07% | 2.751 / 2.972 |

Elapsed time, client CPU, allocations and PING percentiles are medians of the three per-run values. Positive reductions mean lower measured values.
Server CPU brackets the complete three-run process, including connection/test setup, profiling and a separate PING connection.
PING percentiles include network and client scheduling; these are not controlled-load tail-latency SLO measurements.
The probe drops missed ticks rather than queuing them. Pipeline dispatch counts are not packet RTTs.
CPU and allocation sampling plus diagnostics perturb these profiles; native C Arrow timings remain in the suite reports.
Binary identity is fixed per revision within each suite; cross-host build paths can produce distinct binaries across suites.
Metric medians, binary/source identities, sample counts and error counts are in revision-comparison.json; per-run measurements remain in each summary.json.
No claim of statistical significance or universal improvement follows from these ordered revision pairs.

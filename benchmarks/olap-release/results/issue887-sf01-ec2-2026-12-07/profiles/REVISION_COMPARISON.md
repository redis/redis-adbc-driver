# Driver revision profiles

Three instrumented executions per revision and query; all six exact typed result multisets and row counts match per query.
HASH batching uses its disabled default. Test, query and client resource settings match within each pair.
These use different driver source binaries; CPU/allocation differences include the full revision change.
They are attribution profiles, not primary native benchmark timings.

| Query | Go elapsed s, baseline / changed | Client CPU s, baseline / changed | Server CPU s/3 runs, baseline / changed | Allocated GB, baseline / changed | Allocated bytes reduction | Allocations reduction | PING p99 ms, baseline / changed |
|---|---:|---:|---:|---:|---:|---:|---:|
| TPC-H Q1 | 3.631 / 3.456 | 7.741 / 7.151 | 15.755 / 15.467 | 1.853 / 1.569 | 15.35% | 2.86% | 14.562 / 13.924 |
| TPC-H Q9 | 5.132 / 5.123 | 12.440 / 12.409 | 15.247 / 15.332 | 2.888 / 2.888 | -0.00% | -0.00% | 4.413 / 4.824 |
| TPC-DS Q4 | 8.649 / 8.672 | 18.258 / 18.363 | 15.838 / 15.656 | 4.324 / 4.324 | 0.00% | -0.00% | 3.290 / 2.863 |
| TPC-DS Q76 | 8.383 / 8.381 | 9.505 / 9.575 | 16.025 / 16.016 | 1.914 / 1.914 | -0.00% | -0.00% | 0.903 / 1.056 |

Elapsed time, client CPU, allocations and PING percentiles are medians of the three per-run values. Positive reductions mean lower measured values.
Server CPU brackets the complete three-run process, including connection/test setup, profiling and a separate PING connection.
PING percentiles include network and client scheduling; these are not controlled-load tail-latency SLO measurements.
The probe drops missed ticks rather than queuing them. Pipeline dispatch counts are not packet RTTs.
CPU and allocation sampling plus diagnostics perturb these profiles; native C Arrow timings remain in the suite reports.
Binary identity is fixed per revision within each suite; cross-host build paths can produce distinct binaries across suites.
Metric medians, binary/source identities, sample counts and error counts are in revision-comparison.json; per-run measurements remain in each summary.json.
No claim of statistical significance or universal improvement follows from these ordered revision pairs.

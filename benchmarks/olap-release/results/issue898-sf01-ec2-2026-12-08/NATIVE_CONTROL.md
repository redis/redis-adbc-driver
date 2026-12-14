# Balanced native Q1 control

Eight fresh client cases, ABBAABBA on the same idle, preloaded TPC-H host. Each case validates one warm-up plus three timed runs for Redis and DuckDB (64 outputs). Actual library hashes, client resources, successful exits, no OOM and pre/post Software RAM 4x QPF/TLS/RESP3 were audited. No Go CPU/allocation/PING profilers.

| Case | Source | Three Redis timed samples (seconds) | Median |
|---|---|---|---:|
| 0 | baseline | 3.102122, 3.112361, 3.077927 | 3.102122 |
| 1 | changed | 2.906048, 2.981245, 2.905441 | 2.906048 |
| 2 | changed | 2.951295, 2.815425, 2.952909 | 2.951295 |
| 3 | baseline | 3.075384, 2.967882, 3.064512 | 3.064512 |
| 4 | baseline | 3.052267, 3.075321, 3.084015 | 3.075321 |
| 5 | changed | 2.976806, 2.960933, 2.805367 | 2.960933 |
| 6 | changed | 2.975670, 3.011824, 2.948768 | 2.975670 |
| 7 | baseline | 3.145102, 3.027636, 3.060716 | 3.060716 |

Median of case medians: baseline 3.069917 seconds, changed 2.956114 seconds (-3.71%). Nested samples are not independent hosts; this balanced selected-query control does not establish randomized statistical significance or replace full-suite coverage.

[Summary and record digests](native-query-control/summary.json), [full records](native-query-control/records), [audit](native-query-control/audit.json).

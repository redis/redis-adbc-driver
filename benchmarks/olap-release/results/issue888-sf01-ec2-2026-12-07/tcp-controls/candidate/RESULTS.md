# Actual-TCP managed streaming controls

Method `temporary-upstream-review-candidate`; driver `45c90d9653922968ec2638e6293af791e4172a79`; go-redis module `v9.24.1`; 3 repetitions per condition; timed benchmark duration `300ms`.

Actual loopback TCP peer and driver client share one process; full row/key/value validation is included.
Timed benchmarks and instrumented memory controls are separate. These are not Redis or native Arrow query timings.
Memory trials use fresh processes with a warm-up, 1 ms heap sampling plus endpoints, and post-fetch forced GC.
Sampled heap peak is a lower bound including garbage and both endpoints; retained heap includes peer frame, first/last rows, connection and permitted buffer.
CPU covers both endpoints and validation; lifetime ru_maxrss includes construction and warm-up, not just the measured interval.
Reusable cursor-buffer capacity is separate from total frame memory: RawCmd has no reusable cursor buffer (zero here), but its temporary owned frame still allocates and contributes to heap/RSS.
All regressions and every trial remain in summary.json; no universal latency or peak-memory improvement is implied.

Module identity: `github.com/redis/go-redis/v9@v9.24.1`. Temporary experimental replacement: `github.com/alberttwong/go-redis/v9@v9.0.0-20261208021352-9705f6c02587`. This is not a merged official client release.

## Timed complete fetch and validation

| Case / mode | Median ms/op | Allocated B/op | Objects/op | Reusable cursor buffer peak / retained MiB |
|---|---:|---:|---:|---:|
| narrow-page / raw | 13.392 | 11024859 | 90058 | 0.000 / 0.000 |
| narrow-page / stream-retain16MiB | 12.768 | 4550204 | 90025 | 2.000 / 2.000 |
| wide-values-page / raw | 17.761 | 34010452 | 90064 | 0.000 / 0.000 |
| wide-values-page / stream-retain16MiB | 14.168 | 8201482 | 90025 | 8.000 / 8.000 |
| wide-columns-page / raw | 53.555 | 50140653 | 370065 | 0.000 / 0.000 |
| wide-columns-page / stream-retain16MiB | 50.315 | 19678629 | 370028 | 8.000 / 8.000 |
| oversized-frame / raw | 71.081 | 161979880 | 370071 | 0.000 / 0.000 |
| oversized-frame / stream-retain16MiB | 61.770 | 100631281 | 370046 | 32.000 / 0.000 |
| oversized-bulk / raw | 7.105 | 41952328 | 35 | 0.000 / 0.000 |
| oversized-bulk / stream-retain16MiB | 9.478 | 88048734 | 44 | 32.000 / 0.000 |
| four-cursor-pages / raw | 218.370 | 200562624 | 1480260 | 0.000 / 0.000 |
| four-cursor-pages / stream-retain16MiB | 198.818 | 75918304 | 1480109 | 8.000 / 8.000 |

## Separate fresh-process memory controls

All sizes below are MiB; CPU values are seconds for both endpoints and validation. Every trial is in [summary.json](summary.json).

| Case / mode | CPU user / system | Sampled heap peak | Post-GC heap | Lifetime RSS peak |
|---|---:|---:|---:|---:|
| narrow-page / raw | 0.017304 / 0.001793 | 8.923 | 7.503 | 119.238 |
| narrow-page / stream-retain16MiB | 0.012465 / 0.001055 | 9.650 | 9.502 | 119.238 |
| wide-values-page / raw | 0.021183 / 0.007607 | 21.727 | 13.595 | 119.238 |
| wide-values-page / stream-retain16MiB | 0.013946 / 0.002526 | 21.748 | 21.595 | 119.238 |
| wide-columns-page / raw | 0.063400 / 0.013127 | 30.278 | 23.822 | 119.238 |
| wide-columns-page / stream-retain16MiB | 0.056695 / 0.005466 | 31.827 | 31.822 | 119.238 |
| oversized-frame / raw | 0.070169 / 0.043214 | 97.172 | 56.323 | 192.184 |
| oversized-frame / stream-retain16MiB | 0.070429 / 0.015532 | 96.929 | 56.324 | 182.148 |
| oversized-bulk / raw | 0.002395 / 0.009396 | 82.189 | 42.179 | 193.750 |
| oversized-bulk / stream-retain16MiB | 0.006606 / 0.012815 | 110.175 | 42.175 | 213.262 |
| four-cursor-pages / raw | 0.266480 / 0.045796 | 71.576 | 39.770 | 144.547 |
| four-cursor-pages / stream-retain16MiB | 0.212636 / 0.035632 | 64.028 | 47.769 | 137.027 |

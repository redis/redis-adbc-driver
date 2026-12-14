# Actual-TCP managed streaming controls

Method `released-control`; driver `1564f8edeed3f424fe06e02ebb08afcb8e0800b0`; go-redis module `v9.24.1`; 3 repetitions per condition; timed benchmark duration `300ms`.

Actual loopback TCP peer and driver client share one process; full row/key/value validation is included.
Timed benchmarks and instrumented memory controls are separate. These are not Redis or native Arrow query timings.
Memory trials use fresh processes with a warm-up, 1 ms heap sampling plus endpoints, and post-fetch forced GC.
Sampled heap peak is a lower bound including garbage and both endpoints; retained heap includes peer frame, first/last rows, connection and permitted buffer.
CPU covers both endpoints and validation; lifetime ru_maxrss includes construction and warm-up, not just the measured interval.
Reusable cursor-buffer capacity is separate from total frame memory: RawCmd has no reusable cursor buffer (zero here), but its temporary owned frame still allocates and contributes to heap/RSS.
All regressions and every trial remain in summary.json; no universal latency or peak-memory improvement is implied.

Module identity: `github.com/redis/go-redis/v9@v9.24.1`. No module replacement.

## Timed complete fetch and validation

| Case / mode | Median ms/op | Allocated B/op | Objects/op | Reusable cursor buffer peak / retained MiB |
|---|---:|---:|---:|---:|
| narrow-page / raw | 13.003 | 11024854 | 90058 | 0.000 / 0.000 |
| narrow-page / stream-retain16MiB | 14.961 | 6312057 | 160027 | 2.500 / 2.500 |
| wide-values-page / raw | 17.328 | 34010457 | 90064 | 0.000 / 0.000 |
| wide-values-page / stream-retain16MiB | 16.719 | 9734269 | 160027 | 5.000 / 5.000 |
| wide-columns-page / raw | 53.857 | 50140653 | 370065 | 0.000 / 0.000 |
| wide-columns-page / stream-retain16MiB | 62.880 | 28996433 | 700030 | 10.000 / 10.000 |
| oversized-frame / raw | 75.209 | 161979884 | 370071 | 0.000 / 0.000 |
| oversized-frame / stream-retain16MiB | 78.397 | 125326817 | 700046 | 40.000 / 0.000 |
| oversized-bulk / raw | 7.319 | 41952334 | 35 | 0.000 / 0.000 |
| oversized-bulk / stream-retain16MiB | 10.968 | 104856854 | 54 | 40.000 / 0.000 |
| four-cursor-pages / raw | 214.746 | 200562648 | 1480260 | 0.000 / 0.000 |
| four-cursor-pages / stream-retain16MiB | 250.086 | 109694816 | 2800116 | 10.000 / 10.000 |

## Separate fresh-process memory controls

All sizes below are MiB; CPU values are seconds for both endpoints and validation. Every trial is in [summary.json](summary.json).

| Case / mode | CPU user / system | Sampled heap peak | Post-GC heap | Lifetime RSS peak |
|---|---:|---:|---:|---:|
| narrow-page / raw | 0.014392 / 0.004214 | 8.924 | 7.502 | 119.266 |
| narrow-page / stream-retain16MiB | 0.016267 / 0.001328 | 11.753 | 10.002 | 119.266 |
| wide-values-page / raw | 0.021860 / 0.008328 | 21.627 | 13.595 | 119.266 |
| wide-values-page / stream-retain16MiB | 0.015289 / 0.002979 | 20.351 | 18.595 | 119.266 |
| wide-columns-page / raw | 0.060782 / 0.011485 | 30.406 | 23.822 | 119.266 |
| wide-columns-page / stream-retain16MiB | 0.066747 / 0.007470 | 36.105 | 33.822 | 119.266 |
| oversized-frame / raw | 0.063532 / 0.042777 | 97.168 | 56.324 | 196.562 |
| oversized-frame / stream-retain16MiB | 0.076124 / 0.017844 | 108.047 | 56.324 | 195.117 |
| oversized-bulk / raw | 0.003090 / 0.008328 | 82.184 | 42.179 | 193.855 |
| oversized-bulk / stream-retain16MiB | 0.007855 / 0.007457 | 122.179 | 42.179 | 213.973 |
| four-cursor-pages / raw | 0.264337 / 0.043430 | 71.579 | 39.770 | 144.262 |
| four-cursor-pages / stream-retain16MiB | 0.279734 / 0.044607 | 92.215 | 49.770 | 167.176 |

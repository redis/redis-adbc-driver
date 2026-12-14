# Paired actual-TCP streaming comparison

Control `1564f8edeed3f424fe06e02ebb08afcb8e0800b0`; candidate `45c90d9653922968ec2638e6293af791e4172a79`. 72 timed trials and 72 separate fresh-process memory trials.

- Control runs precede candidate runs on one host, with three repetitions per condition. These ordered samples establish no statistical significance or universal improvement.
- Actual TCP, full row/key/value validation, allocation counts and capacities use identical test payloads. RawCmd is a separate control; its unchanged reader can still exhibit timing or memory noise.
- Both loopback peer and client share the CPU/memory allocation; these are not Redis server or native C Arrow query measurements.
- Timed benchmark trials and fresh-process memory trials are separate. CPU includes both endpoints and full validation.
- Sampled heap peak is a 1 ms lower bound including uncollected garbage and both endpoints. Post-GC heap retains the peer frame, first/last decoded page, connection and allowed cursor buffer.
- Lifetime ru_maxrss includes construction and warm-up. Reusable cursor-buffer capacity excludes RawCmd temporary frames; those frames still contribute to heap/RSS. Retention is capped at 16 MiB, not total process memory.
- Positive percentage changes mean increases, negative changes mean decreases. All increases and every trial are preserved; a lower allocated-byte count does not imply lower retained/peak memory.

Values are **control / candidate (relative change)**; all numeric medians and three trial values per metric are in [comparison.json](comparison.json). Original trials and method hashes are in [control](control/summary.json) and [candidate](candidate/summary.json). The [environment receipt](environment.json), [control binary proof](control/dependency-proof.json) and [candidate binary proof](candidate/dependency-proof.json) bind resources and compiled dependency identities.

## Compiled dependency identity

control: `github.com/redis/go-redis/v9@v9.24.1`; no module replacement.

candidate: `github.com/redis/go-redis/v9@v9.24.1` => **temporary experimental replacement** `github.com/alberttwong/go-redis/v9@v9.0.0-20261208021352-9705f6c02587`. This measured binary is not an official merged client release; these measurements do not establish upstream acceptance.

## Timed complete fetch and full validation

Allocation MB below use bytes / 1,000,000. Buffer capacities use MiB (bytes / 1,048,576).

| Case / mode | ms/op | Allocated MB/op | Objects/op | Reusable buffer peak MiB | Retained buffer MiB |
|---|---:|---:|---:|---:|---:|
| narrow-page / raw | 13.003 / 13.392 (+3.00%) | 11.025 / 11.025 (+0.00%) | 90058 / 90058 (+0.00%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| narrow-page / stream-retain16MiB | 14.961 / 12.768 (-14.66%) | 6.312 / 4.550 (-27.91%) | 160027 / 90025 (-43.74%) | 2.500 / 2.000 (-20.00%) | 2.500 / 2.000 (-20.00%) |
| wide-values-page / raw | 17.328 / 17.761 (+2.50%) | 34.010 / 34.010 (-0.00%) | 90064 / 90064 (+0.00%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| wide-values-page / stream-retain16MiB | 16.719 / 14.168 (-15.26%) | 9.734 / 8.201 (-15.75%) | 160027 / 90025 (-43.74%) | 5.000 / 8.000 (+60.00%) | 5.000 / 8.000 (+60.00%) |
| wide-columns-page / raw | 53.857 / 53.555 (-0.56%) | 50.141 / 50.141 (+0.00%) | 370065 / 370065 (+0.00%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| wide-columns-page / stream-retain16MiB | 62.880 / 50.315 (-19.98%) | 28.996 / 19.679 (-32.13%) | 700030 / 370028 (-47.14%) | 10.000 / 8.000 (-20.00%) | 10.000 / 8.000 (-20.00%) |
| oversized-frame / raw | 75.209 / 71.081 (-5.49%) | 161.980 / 161.980 (-0.00%) | 370071 / 370071 (+0.00%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| oversized-frame / stream-retain16MiB | 78.397 / 61.770 (-21.21%) | 125.327 / 100.631 (-19.70%) | 700046 / 370046 (-47.14%) | 40.000 / 32.000 (-20.00%) | 0.000 / 0.000 (n/a: zero control) |
| oversized-bulk / raw | 7.319 / 7.105 (-2.93%) | 41.952 / 41.952 (-0.00%) | 35 / 35 (+0.00%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| oversized-bulk / stream-retain16MiB | 10.968 / 9.478 (-13.59%) | 104.857 / 88.049 (-16.03%) | 54 / 44 (-18.52%) | 40.000 / 32.000 (-20.00%) | 0.000 / 0.000 (n/a: zero control) |
| four-cursor-pages / raw | 214.746 / 218.370 (+1.69%) | 200.563 / 200.563 (-0.00%) | 1480260 / 1480260 (+0.00%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| four-cursor-pages / stream-retain16MiB | 250.086 / 198.818 (-20.50%) | 109.695 / 75.918 (-30.79%) | 2800116 / 1480109 (-47.14%) | 10.000 / 8.000 (-20.00%) | 10.000 / 8.000 (-20.00%) |

## Separate instrumented CPU and allocation controls

| Case / mode | Elapsed ms | CPU user seconds | CPU system seconds | Allocated MB | Allocated objects |
|---|---:|---:|---:|---:|---:|
| narrow-page / raw | 13.677 / 14.216 (+3.94%) | 0.014392 / 0.017304 (+20.23%) | 0.004214 / 0.001793 (-57.45%) | 11.026 / 11.026 (+0.00%) | 90072 / 90073 (+0.00%) |
| narrow-page / stream-retain16MiB | 15.486 / 12.731 (-17.79%) | 0.016267 / 0.012465 (-23.37%) | 0.001328 / 0.001055 (-20.56%) | 6.064 / 4.383 (-27.71%) | 160042 / 90036 (-43.74%) |
| wide-values-page / raw | 19.716 / 19.827 (+0.56%) | 0.021860 / 0.021183 (-3.10%) | 0.008328 / 0.007607 (-8.66%) | 34.012 / 34.012 (-0.00%) | 90079 / 90077 (-0.00%) |
| wide-values-page / stream-retain16MiB | 16.605 / 13.871 (-16.46%) | 0.015289 / 0.013946 (-8.78%) | 0.002979 / 0.002526 (-15.21%) | 9.184 / 7.504 (-18.29%) | 160039 / 90038 (-43.74%) |
| wide-columns-page / raw | 55.777 / 57.384 (+2.88%) | 0.060782 / 0.063400 (+4.31%) | 0.011485 / 0.013127 (+14.30%) | 50.142 / 50.142 (+0.00%) | 370080 / 370080 (+0.00%) |
| wide-columns-page / stream-retain16MiB | 63.533 / 51.933 (-18.26%) | 0.066747 / 0.056695 (-15.06%) | 0.007470 / 0.005466 (-26.83%) | 24.804 / 16.884 (-31.93%) | 700042 / 370039 (-47.14%) |
| oversized-frame / raw | 88.152 / 83.753 (-4.99%) | 0.063532 / 0.070169 (+10.45%) | 0.042777 / 0.043214 (+1.02%) | 161.982 / 161.982 (+0.00%) | 370086 / 370085 (-0.00%) |
| oversized-frame / stream-retain16MiB | 82.093 / 67.592 (-17.66%) | 0.076124 / 0.070429 (-7.48%) | 0.017844 / 0.015532 (-12.96%) | 125.328 / 100.633 (-19.70%) | 700059 / 370061 (-47.14%) |
| oversized-bulk / raw | 7.023 / 6.914 (-1.56%) | 0.003090 / 0.002395 (-22.49%) | 0.008328 / 0.009396 (+12.82%) | 41.954 / 41.953 (-0.00%) | 48 / 47 (-2.08%) |
| oversized-bulk / stream-retain16MiB | 9.271 / 13.390 (+44.43%) | 0.007855 / 0.006606 (-15.90%) | 0.007457 / 0.012815 (+71.85%) | 104.858 / 88.050 (-16.03%) | 66 / 59 (-10.61%) |
| four-cursor-pages / raw | 221.039 / 224.341 (+1.49%) | 0.264337 / 0.266480 (+0.81%) | 0.043430 / 0.045796 (+5.45%) | 200.565 / 200.565 (-0.00%) | 1480280 / 1480278 (-0.00%) |
| four-cursor-pages / stream-retain16MiB | 270.958 / 207.568 (-23.39%) | 0.279734 / 0.212636 (-23.99%) | 0.044607 / 0.035632 (-20.12%) | 99.212 / 67.532 (-31.93%) | 2800124 / 1480114 (-47.14%) |

## Separate heap and RSS controls

All sizes below are MiB.

| Case / mode | Sampled heap peak | Post-GC retained heap | Lifetime RSS peak | Reusable buffer peak | Retained buffer |
|---|---:|---:|---:|---:|---:|
| narrow-page / raw | 8.924 / 8.923 (-0.01%) | 7.502 / 7.503 (+0.01%) | 119.266 / 119.238 (-0.02%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| narrow-page / stream-retain16MiB | 11.753 / 9.650 (-17.89%) | 10.002 / 9.502 (-4.99%) | 119.266 / 119.238 (-0.02%) | 2.500 / 2.000 (-20.00%) | 2.500 / 2.000 (-20.00%) |
| wide-values-page / raw | 21.627 / 21.727 (+0.46%) | 13.595 / 13.595 (-0.00%) | 119.266 / 119.238 (-0.02%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| wide-values-page / stream-retain16MiB | 20.351 / 21.748 (+6.87%) | 18.595 / 21.595 (+16.13%) | 119.266 / 119.238 (-0.02%) | 5.000 / 8.000 (+60.00%) | 5.000 / 8.000 (+60.00%) |
| wide-columns-page / raw | 30.406 / 30.278 (-0.42%) | 23.822 / 23.822 (+0.00%) | 119.266 / 119.238 (-0.02%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| wide-columns-page / stream-retain16MiB | 36.105 / 31.827 (-11.85%) | 33.822 / 31.822 (-5.91%) | 119.266 / 119.238 (-0.02%) | 10.000 / 8.000 (-20.00%) | 10.000 / 8.000 (-20.00%) |
| oversized-frame / raw | 97.168 / 97.172 (+0.00%) | 56.324 / 56.323 (-0.00%) | 196.562 / 192.184 (-2.23%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| oversized-frame / stream-retain16MiB | 108.047 / 96.929 (-10.29%) | 56.324 / 56.324 (+0.00%) | 195.117 / 182.148 (-6.65%) | 40.000 / 32.000 (-20.00%) | 0.000 / 0.000 (n/a: zero control) |
| oversized-bulk / raw | 82.184 / 82.189 (+0.01%) | 42.179 / 42.179 (+0.00%) | 193.855 / 193.750 (-0.05%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| oversized-bulk / stream-retain16MiB | 122.179 / 110.175 (-9.82%) | 42.179 / 42.175 (-0.01%) | 213.973 / 213.262 (-0.33%) | 40.000 / 32.000 (-20.00%) | 0.000 / 0.000 (n/a: zero control) |
| four-cursor-pages / raw | 71.579 / 71.576 (-0.00%) | 39.770 / 39.770 (-0.00%) | 144.262 / 144.547 (+0.20%) | 0.000 / 0.000 (n/a: zero control) | 0.000 / 0.000 (n/a: zero control) |
| four-cursor-pages / stream-retain16MiB | 92.215 / 64.028 (-30.57%) | 49.770 / 47.769 (-4.02%) | 167.176 / 137.027 (-18.03%) | 10.000 / 8.000 (-20.00%) | 10.000 / 8.000 (-20.00%) |

# Larger Arrow batches

[Main performance comparisons](../README.md#bulk-ingestion).

The later two-host study selected a **4,096-row ceiling** automatically in
`fastest` with module **0.12.0**. Relative to 128 rows, 10,000-row live appends
improved **2.91–2.95×** for narrow rows and **1.09×** for wide rows.

| Insert fixture | 128 rows A (s) | Auto A (s) | Speedup A | 128 rows B (s) | Auto B (s) | Speedup B |
|---|---:|---:|---:|---:|---:|---:|
| 10,000 rows × 3 fields | 0.378 | 0.128 | 2.95× | 0.379 | 0.130 | 2.91× |
| 10,000 rows × 105 fields | 2.920 | 2.672 | 1.09× | 2.931 | 2.680 | 1.09× |

Larger commands blocked neighboring clients longer: same-shard GET p99 rose
from roughly **5 to 40 ms** for narrow rows and **37 to 87–88 ms** for wide rows.
The chosen ceiling met the study's **100-ms p99 / 250-ms maximum** bounds. A
512-row ceiling was faster for wide rows but exceeded the p99 bound. Applications
with tighter latency needs can request 128 explicitly.

These December 15 Go ADBC trials used integer/string fixtures, all public fields
indexed, TLS and AOF always. Timing covers bound ExecuteUpdate through conversion,
framing and acknowledgment, alongside a GET canary. Setup, input construction/
binding and validation are excluded. Final cells are medians of seven measured
trials, measuring durable acknowledgment. The sweep and confirmation contain
**288 trials**, with every stored field validated. This fixture and clock differ from the
[COPY comparison](../README.md#postgresql-copy-versus-redis-inserts).

<details>
<summary>Batch settings and safety limits</summary>

Set `adbc.redis.arrow_insert_batch_rows=auto|1..8192` on the database or connection.
`auto` requests 4,096 in `fastest` and 128 in `standard`. The module setting
`arrow.hash-insert-max-rows` accepts 128..8192 and defaults to 4,096. Older modules
and unavailable optional probes retain 128-row requests. Commands also obey
**1 MiB**, **128-field** and **65,536 decoded-cell** budgets. Live appends retain
4,096-row validation windows, so actual commands can be smaller than the ceiling.

</details>

[Configuration, complete sweep, latency samples and exact source evidence](insert-batches/results/2026-12-15/README.md).

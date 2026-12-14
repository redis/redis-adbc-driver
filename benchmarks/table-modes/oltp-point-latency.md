# Warm OLTP point reads

Run this benchmark on a dedicated, disposable Redis Software database. The
harness resets the database and builds a 1,000-row fixture. Redis Software
setup verifies the 4× Query Performance Factor (QPF) policy before running the
harness. Use one shard for the latency comparison. Use three shards for a
separate routing and fallback check.

The SQL cases fetch two BIGINT columns and one VARCHAR by exact key or row ID.
They use persistent connections and consume and release the complete typed
result. The native controls use HMGET for the same three fields and convert
both integers. Each run measures 576 warm requests per case from a single
client. The harness varies the row IDs and reverses the order of cases between
rounds. The Python run uses redis-py with hiredis and ADBC DBAPI by default.
The reported p50 and p95 are nearest-rank quantiles of pooled samples.

On the patched driver, the warm live query can pipeline its registry HGET,
FT.INFO and guarded Arrow HASH read. The guarded command checks the exact
registry value and the native read permissions before returning the HASH as
Arrow IPC. The managed and unmanaged cases use a Redis Function to prove
catalog state, read projected fields and retire the statement pin in a
same-shard call. The managed read pipelines a separate FT.INFO through the
Search proxy in the same exchange. The unmanaged function checks FT.INFO
inside its call. Both return native Redis values to the driver, which
constructs the Arrow result. The Python shared driver uses deterministic
release for result streams.

## Local results

Redis Software 8.8.0, one RAM shard, TLS, RESP3, verified 4× QPF, Redis Arrow
module 0.10.0 with the guarded read. The client and the Software container ran
on the same arm64 host.

Six runs with the Arrow backend, 3,456 samples per case. Values are p50 / p95
in milliseconds.

| Read | Go | Python |
| --- | ---: | ---: |
| Native HMGET control | 0.190 / 0.255 | 0.223 / 0.282 |
| Live SQL | 0.280 / 0.392 | 0.304 / 0.488 |
| Managed SQL | 0.319 / 0.459 | 0.338 / 0.474 |
| Unmanaged SQL | 0.327 / 0.429 | 0.345 / 0.503 |

The Python control used redis-py 8.2.1 with hiredis 3.5.0. All pooled p50 and p95
values were within 2× of both controls. With the same patched driver and the
native backend selected, live SQL measured 0.854 / 1.278 ms in Go and
0.845 / 1.165 ms in Python across two runs. Managed and unmanaged SQL showed
similar timing with either backend because the point reads use native values.

The latency measurements apply to one-client warm hits with this small
projection. A separate three-shard Software run returned the expected rows
in all modes. Managed reads still used the pipelined snapshot function.
Live and unmanaged used their fallback paths on this fixture. Cold
metadata, misses and general SQL can use the regular query paths.

## Reproduce

Build and package the patched module for the Software image and architecture.
From the companion driver checkout, point `SOFTWARE_ARROW_MODULE_DIR` at the
directory containing that package. Use an unused Compose project name and
unused local ports. If Python samples are wanted, create a virtual environment
with `adbc-driver-manager`, `pyarrow` and `redis[hiredis]`, then set
`REDIS_OLTP_POINT_PYTHON` to its interpreter.

```bash
cd go
export COMPOSE_PROJECT_NAME=adbc-oltp-benchmark
export SOFTWARE_API_PORT=29447 SOFTWARE_DB_PORT=26387 SOFTWARE_SHARDS=1
export SOFTWARE_ARROW_MODULE_DIR=/absolute/path/to/packaged/module

bash software-setup.sh --exec bash -ec '
  export REDIS_SNAPSHOT_URI="$REDIS_URI"
  export REDIS_OLTP_POINT_DRIVER="$PWD/build/libadbc_driver_redis.dylib"
  if [ -n "${REDIS_OLTP_POINT_PYTHON:-}" ]; then
    go build -tags driverlib -buildmode c-shared -o "$REDIS_OLTP_POINT_DRIVER" ./pkg
  fi
  go test -c -o build/oltp-point.test .
  for run in 1 2 3 4 5 6; do
    REDIS_OLTP_POINT_BACKEND=arrow REDIS_OLTP_POINT_OUT="$PWD/build/oltp-arrow-$run.json" \
      build/oltp-point.test -test.run "^TestOLTPPointLatency$"
  done
'
```

On Linux, use a `.so` suffix for the shared driver. To isolate the module's
impact, repeat with `REDIS_OLTP_POINT_BACKEND=native` and distinct output files.
The JSON contains per-sample timings, an untimed Redis command trace and Arrow
receipt counters. A live guarded receipt includes IPC bytes. The snapshot
function receipts count atomic reads.

# Execution diagnostics

Issue [#155](https://github.com/redis/redis-adbc-driver/issues/155) adds the optional statement setting
`adbc.redis.execution_diagnostics_file`. It is also a database and connection
option that names a directory; see [below](#database-and-connection-option). The driver atomically replaces this
JSON file once per second during execute, then writes `execute_returned` or
`execute_failed` when execute ends.

```python
cur.adbc_statement.set_options(**{
    "adbc.redis.execution_diagnostics_file": "/tmp/query.execution.json"
})
cur.execute(sql)
```

Snapshots include the actual worker grant, execution phase, scan/grouping plan,
string exactness metadata, residual predicate, pagination caps, pushed LIMIT,
processed/matched rows, and aggregate progress. The sampler reads atomics and
immutable metadata inside the driver; it never calls the busy ADBC handle.
Plans include query literals and column metadata, so sidecars use owner-only
file permissions. Connection credentials and URIs are not serialized from the
configuration, and snapshots contain no result rows.
File failures cannot replace the query outcome. Use a distinct path for each
trial to preserve earlier measurements.

## Arrow module resource settings

When an execution discovers source-insert limits through `ARROW.LIMITS`, its
existing diagnostics file includes the latest valid resource observation:

```json
{
  "arrow_module_limits": {
    "segment-postings-max-memory": 25165824,
    "worker-queue-limit": 16,
    "observed_at": "2026-12-17T00:00:00Z"
  }
}
```

`segment-postings-max-memory` is the shard's configured budget in bytes for
shared derived postings and block statistics (0..25,165,824). Zero prevents new
allocations while permitting reuse of existing metadata. `worker-queue-limit`
is the admitted number of waiting async segment jobs (1..1,024); it excludes
the two running module workers. These are configured limits, not current memory
usage, queue occupancy, or the driver's `worker_grant`.

The driver records both values together from each successful existing discovery
reply. This adds no Redis requests and requires no `CONFIG` permission. The
values are informational; they do not change batching or retry behavior.
`observed_at` is the client's UTC observation time. Sampling the diagnostics file
does not refresh the server settings.

This is the last observation for this execution's most recently discovered
shard, not a cluster-wide snapshot. An execution that never performs source-insert
limit discovery, including a SELECT-only query, omits `arrow_module_limits`.
Before any valid observation the field is absent. Missing or malformed resource
fields leave the prior observation intact; a failed discovery does too. A later
configuration change remains invisible until the next successful discovery.
No routing key, server address, credentials, or raw discovery reply is included.

See [dynamic Arrow batching](arrow-dynamic-batching.md) for discovery and admission.

## Database and connection option

Clients that create their own statements and expose no statement options,
such as DuckDB's `adbc_scanner` with an attached catalog, can set the same key
as a database option (for example in `ATTACH ... (TYPE adbc, ...)`) or as a
connection option ([#756](https://github.com/redis/redis-adbc-driver/issues/756)).

- **It names a directory.** Every SQL execution that sets no statement path
  writes its own file there, `<start UTC>-<pid>-<sequence>.execution.json`
  (for example `20261202T010203.456Z-4242-000017.execution.json`). Names sort
  by start time and never collide. Statements running at the same time on one
  connection therefore never overwrite one another.
- **The driver creates the directory** (mode 0700) when it is missing. An
  existing non-directory is refused with `InvalidArgument`. The files are
  owner-only, as before.
- **Precedence:**
  - A connection value replaces the database's.
  - A new connection starts from the database's value, as it was when the connection opened.
  - A statement's own value replaces both and remains an exact file path. A statement value of `""` turns diagnostics off for that statement. A connection value of `""` turns the database's directory off for that connection.
- **The directory is not cleaned up.** Executions add files, and remove nothing.
- **Partitioned reads** ([#767](https://github.com/redis/redis-adbc-driver/issues/767)),
  which DuckDB uses for `READ_ONLY` attachments, are recorded too:
  - **Planning.** `ExecutePartitions` is one execution, with phase
    `partition_planning` until planning sets its own. It writes to the
    statement's path, else a new file in the connection's directory, and ends
    `execute_returned` or `execute_failed`.
  - **Reads.** Each `ReadPartition` is its own execution, in the reading
    connection's directory. A read has no statement, so only a database or
    connection value applies.
  - **A read is sampled until its stream closes,** not only until
    `ReadPartition` returns, so its counters cover the whole partition. The
    final status is written before the reader's close returns:
    - `stream_closed`: at its end, on `Release`, or when closed early;
    - `stream_failed`: the reader closed with an error, such as a cancellation;
    - `execute_failed`: the read failed before it returned a reader.
  - **A reader that is never released** keeps its sampler running, as it keeps
    its other resources.
- Read-write attachments, `adbc_scan` and `adbc_scan_table` use one stream per
  scan, which records as a statement execution.
- **Overlapping executions undercount some metrics.** The connection-level
  byte and command counters (`connection_read_bytes`,
  `connection_written_bytes`, `redis_commands`) go to the execution that
  started most recently on that connection, and stop when it ends. Executions
  that overlap on one connection therefore undercount them. The other fields
  are per execution.

`execute_returned` records the end of execute, not successful Arrow fetch,
independent output validation, or valid LIMIT ties. For streamed results the
sampler stops when execute returns; subsequent fetch time belongs to the
caller's fetch stage.

## Stage history and heap profiles

Two opt-in aids ([#760](https://github.com/redis/redis-adbc-driver/issues/760))
replace the local debug builds that found the causes of the 2026-11 TPC-DS SF1
failures on Flex. Both are off by default. Each is a statement, connection
and database option, with the same precedence as the diagnostics directory: a
statement starts from its connection's value and a connection from the
database's, as it was when the connection opened. Either can be turned on for
one statement without a rebuild:

```python
cur.adbc_statement.set_options(**{
    "adbc.redis.execution_diagnostics_file": "/private/q72.execution.json",
    "adbc.redis.execution_diagnostics_stages": "50",
    "adbc.redis.execution_heap_profile_dir": "/private/q72-heap",
})
```

- **`adbc.redis.execution_diagnostics_stages`** (an integer from 0, off, to
  1000) keeps a plan history in the diagnostics file. Without it, a file shows
  only the latest plan, so a query that changes plan or runs several sub-plans
  (CTEs, unions, subqueries) loses its earlier stages.
  - **What is kept.** `stages` lists the newest stages, the current one last,
    up to the value given. Each entry has `stage` (from 1), `current`, the
    `plan`, and `phase`, `elapsed_seconds`, `processed_rows`, `matched_rows`,
    `redis_commands` and `connection_read_bytes` as of when a later plan
    replaced it (now, for the current stage). The counters are the
    execution's cumulative values, so a stage's own work is the difference from
    the previous entry.
  - **`stages_dropped`** counts the older stages that did not fit.
  - It needs a diagnostics file; without one nothing is recorded. Concurrent
    sub-plans become stages in the order they set their plans.
- **`adbc.redis.execution_heap_profile_dir`** names a directory for Go heap
  profiles, in pprof's gzipped format (`go tool pprof <file>`).
  - **Files.** While an execution runs, the driver writes
    `<start UTC>-<pid>-<sequence>.heap-NNNN.pb.gz` every 10 seconds, numbered
    from `0001`, and keeps the newest 30. When the execution ends it writes
    `….heap-final.pb.gz`. Each execution gets its own prefix, named like a
    diagnostics directory's files; an execution's diagnostics file records its
    pattern as `heap_profiles`.
  - **No diagnostics file is needed.** An execution with only a heap
    directory writes its profiles and no JSON.
  - **What a profile shows.** Profiles are of the whole process, so they include
    other executions running at the same time. They report in-use and
    cumulative allocations by call stack as of the most recent garbage
    collection. They hold function names and sizes, not SQL text or values.
  - **Files and errors.** The driver creates the directory (mode 0700) when it
    is missing; an existing non-directory is refused with `InvalidArgument`.
    Profiles are owner-only, and a file failure never changes the query
    outcome. Like the diagnostics directory, the directory is not cleaned up:
    the newest-30 bound is per execution.
- **What they record.** Neither aid records anything diagnostics do not
  already record. Stages are plans that the file already shows one at a time,
  so they contain the same query literals and column metadata; keep them
  private, like the file.
- **The OLAP harness** turns both on for its instrumented runs from a private
  profile; see its [README](../benchmarks/olap-release/README.md#per-query-diagnostics).

## Metric scope

- `worker_grant` is the actual grant in the latest execution, zero if none
  was admitted. It is not inferred from process CPU usage.
- `redis_round_trip_worker_seconds` includes pool wait, Redis/network wait,
  and reply decoding. `socket_read_worker_seconds` measures client read waits.
  Both include operations in flight and sum concurrent worker time.
- `connection_read_bytes` and `connection_written_bytes` count RESP bytes on
  that connection during execute, including connection maintenance and
  retries. TLS framing is excluded. `redis_server_profile` remains null;
  client waits do not measure server CPU or isolate a Redis execution stage.
- `processed_rows` counts fetched scan candidates, including disappeared
  HASHes; `matched_rows` counts decoded rows passing residual predicates.
- `flex_window_counts` counts the Flex row-ID windows of Search filters the
  execution counted, and `flex_window_refusals` the filters whose candidate
  budget they proved exceeded, so that the reader used exact directories
  without counting or fetching the whole set
  ([Flex](redis-flex.md)). Both are 0 without Flex.
  Partitioned server tuples instead report `represented_rows` in aggregate
  metrics. Failed/replayed attempts can contribute to counters more than once.
- `logical_value_bytes` counts returned tuple field/value content, not wire
  framing. `row_scan_partitions` includes intentionally narrow scans;
  `row_fallbacks` counts retries of attempted server tuple plans.
- Spill read/write bytes include intermediate merge passes. Spill read/write
  seconds measure file I/O; sort seconds measure in-memory sorting.
  `partition_fetch_worker_seconds` includes scan-page decoding/filtering.
  `merge_elapsed_seconds` includes the current merge; the older
  `merge_wall_seconds` field records completed merges only.
- Allocation and heap snapshots cover the Go process, including other
  goroutines and diagnostic work. They are not per-query allocation counts.

Metrics observed before termination are incomplete lower bounds. Concurrent
worker seconds can exceed wall time. The diagnostic format is versioned;
version 1 contains the fields described here.

## ClickBench retention

`trial.py` enables this setting for each trial, writing `qNN-T.execution.json`.
The Python stage sampler and supervisor read that file without issuing ADBC
calls during execute. Killed trials retain its latest snapshot under
`partial_diagnostics.execution_diagnostics`, alongside process CPU, RSS, and
stage timings. Their failure type and null timing remain unchanged. Older
driver versions that reject the option still execute and record the diagnostic
setup failure separately. The runner clears stale sidecars before each trial.

See the [local execution-path report](../benchmarks/clickbench/execution-323/report.md)
for correctness coverage, reproducible profiles, independent validation, and
remaining full-scale acceptance work.

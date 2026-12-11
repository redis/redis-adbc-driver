# Isolated SF1 analytical query harness

Compares native DuckDB, direct Redis ADBC, and optionally DuckDB over a Redis ADBC catalog. This is an informal end-to-end comparison, not an audited TPC result. The 2026-12-07 request authorizes all three suites at SF 0.1 on EC2 against DuckDB, direct Redis ADBC, PostgreSQL ADBC and ClickHouse Arrow. SF 1 and SF 10 remain outside that request.

Setup, each engine, and validation run in fresh sequential processes. The coordinator imports neither database engine. DuckDB exits before Redis starts; the Redis process opens no source DuckDB database or reference results. Each engine performs one warm-up and three fully fetched timed runs. Export/validation occur outside timing. Private typed result files retain exact Python values; external sorting uses 4096-row chunks and 32-way merges, preserving duplicates and the numeric tolerance (relative 1e-7, absolute 1e-6). Output ordering and exact cross-engine type identity are not validated. Temporary files are trusted child-created pickle files inside mode-0700 directories; never supply untrusted artifacts. Each engine worker hashes the exact bytes it writes, fsyncs each result file and records its size and SHA-256 in its status file. The validator hashes the same bytes it decodes, including its own sort/merge scratch runs, and checks them against that record. Only the result files cross processes through the private profile. The scratch runs never leave the validator, so they go to a per-query mode-0700 directory in the client's local temporary storage (`TMPDIR`, else `/tmp`), which the coordinator removes even if the validator is killed. On a macOS Docker Desktop bind mount the validator's own unsynced `sort-0` once reopened empty, failing the DuckDB reference (TPC-DS SF1 Q72 and SF 0.1 Q78, both then `not_run_no_reference` for Redis); a moment later the same file read back as zeros (Q72) or as exactly the recorded bytes (Q78). fsync does not prevent that on such a mount, but a stress loop saw it only within about a millisecond of the write; the engines' result files are reopened only by a later validator process. Each record's `validation_scratch_filesystem` says whether that scratch is on a `separate` filesystem from the private profile or the `same` one; in the release client container `/tmp` is container-local. If `/tmp` is a small tmpfs, set `TMPDIR` to local disk: scratch can reach a few times the size of the two result files being compared. A file that cannot be decoded, or that decodes but does not match its record, is `validation_failed` with an `<engine>_artifact_problem`: file, role, objects decoded, decode offset and error, and the bytes the decoder consumed (`bytes_consumed`, `sha256_consumed`), with the recorded size/digest prefix. The read-back size/digest prefix, the zero bytes at the decode offset and the first all-zero 4 KiB page come from a separate re-read after the failure, and the message says when that re-read matches the record. So a re-read that matches does not mean the decoder saw those bytes. There is no retry: a file that the decoder saw differently is never accepted. It is never reported as a `mismatch`: it says nothing about whether the engine's result was correct.

**Reference corrections.** DuckDB evaluates a few reference cells with other numeric semantics than the PostgreSQL ones the direct Redis route implements. The validator then corrects those reference cells, only when validating the `redis` engine, before the usual comparison. The DuckDB reference file itself is unchanged, and `duckdb` and `duckdb_adbc` (DuckDB's planner) validate against it as before. The tolerance never changes. The one correction is TPC-DS Q78's `ratio`, `round((ss_qty*1.00)/(coalesce(ws_qty,0)+coalesce(cs_qty,0)),2)` ([#749](https://github.com/redis/redis-adbc-driver/issues/749)). DuckDB divides it in `DOUBLE`, so an exact half-cent tie such as 23/40 = 0.575 lies just below 0.575 and rounds to 0.57. PostgreSQL's `numeric` quotient is exact and rounds half away from zero, to 0.58. The validator recomputes the quotient exactly from the reference row's own `store_qty` and `other_chan_qty`. Both are integer sums, compared as usual. A reference cell changes only when it is a `DOUBLE` value one cent toward zero from an exact tie; any other difference still fails. Setup metadata lists the suite's `reference_corrections`. A Redis record names the rule in `redis_reference_correction`, with the number of reference cells it changed (`cells`) after a complete validation; a failed validation names the rule without a count.

Failures distinguish setup/execute/export, engine crashes, and separate validation failures. No DuckDB reference means no Redis-backed queries. Ratios require successful validation. After a failed validation (mismatch, unreadable artifact or validator timeout) the engine's result and status files, with copies of the DuckDB reference, move to `failed-artifacts/<suite>-q<query>-<engine>-<UTC>-*/` inside the private profile (mode 0700), and the record names that folder relative to the profile in `<engine>_retained_artifacts`. They are trusted pickles like the originals; inspect them only with this harness and delete them when finished.

Each engine worker's stderr goes to a private file in the per-query folder ([#755](https://github.com/redis/redis-adbc-driver/issues/755)), so a driver crash's Go runtime trace is not lost.
- **When the worker fails** (`worker_failed`: a non-zero exit, a signal, the 270-second limit, or a missing or invalid status), the file moves to its own `failed-artifacts/<suite>-q<query>-<engine>-<UTC>-*/<engine>-stderr.log`.
- **The record has no stderr content,** because stderr can echo SQL literals. `<engine>_worker.stderr` gives only the file name relative to the profile (`retained`), its total `bytes` and `kept_bytes`.
- **A large stderr** keeps its first and last 512 KiB, with the omitted byte count between them. A Go fatal error prints its cause and the failing goroutine first.
- **An empty stderr** records `{"bytes": 0}`. A passing worker's stderr is deleted and not recorded.
- A Go `c-shared` driver doesn't dump a trace for a signal sent from outside the process, such as a `kill -ABRT`. Its own fatal errors do print one.

Historical shared-worker output and duplicate query records are refused; use a new output directory. A supervisor cancellation/outer timeout kills its entire query process group. Each statement has a 60-second deadline; process ceilings include result export and validation overhead.

## Prerequisites

Run inside a Linux ARM64 client sharing an owned Redis Software server's network namespace, with authenticated TLS and effective active 4× QPF verified before tests. Do not substitute Redis Community or unsupported services. The caller supplies a dedicated preloaded fixture or explicitly chooses to load it. No database is automatically reset.

Install DuckDB, the Redis ADBC release wheel, PyArrow and ADBC driver manager, plus `redis-py` for the [Flex compaction gate](#flex-index-compaction-gate) and the [Flex object sample](#per-query-diagnostics). A private directory supplies `connection.json` (`uri` and optional `db_kwargs`), `server.json` containing verified public settings only, and `tpch-sf0.1.duckdb` or `tpcds-sf0.1.duckdb`. First-time preparation uses the DuckDB TPC-H and TPC-DS generators at the selected scale. SSB also needs upstream `ssb-tools` and generated `ssb-dbgen` files. Set `SSL_CERT_FILE`. Data, credentials, license files and operational identifiers must stay outside public output.

### Scale factor and driver provenance

`--scale-factor` (default `0.1`; `run.py` and `supervise.py`) names the source's scale ([#754](https://github.com/redis/redis-adbc-driver/issues/754)).
- **The source file is per scale:** `tpch-sf0.1.duckdb` at SF 0.1; SF1 keeps `tpch-sf1.duckdb`. A missing TPC-H or TPC-DS source is generated at that scale.
- **Setup checks it against the source** before loading or writing `metadata.json`, and refuses a mismatch with `suite_error`:
  - TPC-H: `supplier` has 10,000 × SF rows. SSB: `supplier` has 2,000 × SF rows.
  - TPC-DS: `customer` has 100,000 × SF rows below SF1 (measured at SF 0.1), and the TPC-DS specification's count at its standard scales (SF 1, 10, 100, 300, 1,000 and up). Other TPC-DS scales are refused, because the harness has no verified count for them.
  - The loads' own count check then ties each Redis table to that source.
- **`metadata.json`** records `scale_factor` and `scale_factor_check` (`table`, `source_rows`, `expected_rows`), and the prepared event carries the scale too.
- **The Redis library that was loaded:**
  - `driver_library` gives the file name and SHA-256 of the library the Redis routes load, never its path. Its `source` is `REDIS_ADBC_LIBRARY` when that override is set, else `package`.
  - `driver_info` is the driver's own ADBC GetInfo answer: vendor and driver name and version, Arrow and ADBC versions. A build's `driver_version` is whatever `make build` linked in (`VERSION`, default `v0.1.0`), so the SHA-256 is what identifies a source build.
  - `driver_package` is the installed `adbc-driver-redis` wheel's version. Before #754 that value was recorded as `driver`, even when another library was loaded.
- **Every query record** repeats the library in `redis_worker.provenance.redis_library` (with `driver_info`) and `duckdb_adbc_worker.provenance.redis_library`. DuckDB over Redis ADBC also keeps its earlier `redis_library_sha256`.

Records made before #754 keep their fields. Their folders' READMEs give the real scale and library, for example [`sf01-flex-a15b1e5c`](results/sf01-flex-a15b1e5c/README.md).

The caller owns server topology, resource limits, source/release checksums, and provenance. `run.py` does not provision servers or verify their management API itself. Preparation/loading is separate from query timing. SQL is exported unchanged into `OUTPUT/SUITE/queries/`; the query-only path requires that export to exist. To avoid silently loading additional tables, focused debugging should preload only the referenced tables independently.

### Host memory on macOS

On a macOS host running the server or client in the Docker Desktop VM, check host memory before trusting a timing.
- **What happened:** on 2026-12-01, macOS compressed and swapped the VM's memory, and TPC-DS SF1 Q16 on a local Flex fixture went from 12.6–15.0 s to 24–211 s. Nothing in Redis or driver diagnostics showed it, and lowering the VM's memory, rebooting and reloading did not restore it.
- **Details:** see the [record](../../docs/sdlc/changes/mac-host-memory-timing/validation.md).
- **The client route doesn't matter:** this happens on the Linux namespace route too.

Sample `vm_stat` with the fixture idle, then again around each timed query or pass, and record the rates with the result:

```bash
page=$(vm_stat | sed -n 's/.*page size of \([0-9]*\) bytes.*/\1/p')
sample() { vm_stat | awk '/^Decompressions/ {d = $2} /^Compressions/ {c = $2} END {sub(/\./, "", d); sub(/\./, "", c); print d, c}'; }
read d0 c0 < <(sample); sleep 20; read d1 c1 < <(sample)
echo "decompress $(( (d1 - d0) * page / 20 / 1048576 )) MiB/s, compress $(( (c1 - c0) * page / 20 / 1048576 )) MiB/s"
sysctl vm.swapusage
```

While host decompression during a query stays above about 100 MiB/s, treat the timing as host-limited. Report it with the rates, not as driver or server performance. Every sampled slow run decompressed 383 MiB/s or more. No valid run has been sampled yet, so this threshold is a proposal. Use a Linux host for SF1 Flex timings that must be valid. Earlier macOS timings keep their recorded environment: they were not sampled, so whether they were host-limited is unknown.

## Flex index compaction gate

On Redis Software Flex, a new Search index keeps one disk entry per document per field until the disk GC's first cycle compacts it. Until then every NUMERIC term scans all of a field's entries: about 0.6 s per term at 6.0M documents, against 6–11 ms afterwards. The first cycle came 5.9–9.4 minutes after `FT.CREATE` on the measured fixture, and Redis Software gives clients no way to start it. See [flex-index-compaction](../../docs/sdlc/changes/flex-index-compaction/spec.md).

So on a Flex profile (`db_kwargs["adbc.redis.flex"]` is `"true"`, or `server.json` has `search_on_bigstore: true`) the harness does not time an index that has not been compacted:

- **Setup** (after loading, or the count check with `--reuse-loaded`) polls `FT.INFO` for every Search index every 15 s, for up to 15 minutes. It maps each index to the loaded table whose columns contain its public fields (driver fields start with `__`). Every table needs at least one index, and each of its indexes must show `gc_stats.total_cycles` ≥ 1 and `disk_num_keys` below `num_docs` for every NUMERIC field that has disk entries. A field no document has, such as the driver's deletion marker on a table without deletes, reports no `disk_num_keys` and has nothing to scan; an index where no NUMERIC field reports them is not verified. Otherwise setup fails with `suite_error`, so `--load-only` exits non-zero and `supervise.py` stops before any query. Indexes with fewer documents than the verified `search-fork-gc-clean-threshold` (default 100) do not block: the GC may never run on them, and their full scan is that small.
- **Each query** rechecks the same state just before timing, without waiting. It refuses with a `flex_compaction_refused` event if setup recorded no passed gate (run `--load-only`, with `--reuse-loaded` for a loaded fixture, first) or if any index no longer qualifies. After a shard restart `total_cycles` starts again at 0, so a restarted fixture is refused until a new cycle runs. Under `supervise.py` a refused query gets a coordinator-failure record (`failed_phase` `coordinator`) and the pass continues with the next query.
- **Opt-in small-index exemption:** small single-batch indexes may never get a first cycle. On 2026-11-26 SSB `date_` (2,556 rows) and `supplier` (2,000) had none after 26 and 19.5 minutes ([record](../../docs/sdlc/changes/flex-ssb-compacted/validation.md#small-indexes-without-a-first-cycle)). A profile can set `"flex_compaction_exempt_max_docs"` (an integer from 1 to 10,000) in `connection.json`; the default is strict. An uncompacted index with at most that many documents is then `exempt_uncompacted` instead of blocking. Every exempt table needs its `FT.CREATE` time (UTC, from the shard log's "Successfully created index") in a private `flex-index-created.json`, for example `{"date_": "2026-11-26T04:03:16.434Z"}`. The gate also profiles one existing point term on the table's first NUMERIC column (`FT.PROFILE … NOCONTENT LIMIT 0 0`). It reads the term's value with `HGET` from the row HASH of a `NOCONTENT` match, so the probe does not depend on Search content loading. It also compares one `NOCONTENT` page of 100 documents with a `RETURN` page of the same query: after a Flex fixture restarted on 2026-12-01, `RETURN` pages lost documents and `total_results` shrank to match, while `NOCONTENT` kept them all ([record](../../docs/sdlc/changes/flex-gate-content-probe/validation.md)). A loss that a second comparison confirms refuses at once, without waiting out the bound, and names the counts, for example `Search content loading drops documents (RETURN 29 of 100, total_results 229 of 300); reload the fixture`. Without the time, the profile or a passing comparison, the exemption is refused. A failed probe records its exception class and message, with the index name removed. Larger indexes are never exempt, and are not compared. An exempt table that has compacted is recorded under `exemption.not_needed`.
- **Provenance:** `metadata.json` (`flex_index_compaction`) and each query record keep, per table and index, `num_docs`, `gc_total_cycles`, the largest and each NUMERIC field's `disk_num_keys`, plus the wait. Exempt indexes add `uncompacted_reasons`, `ft_create_utc`, `minutes_since_ft_create`, `point_term_profile` (total and iterator milliseconds) and `content_loading` (page, returned, missing and both `total_results` counts, comparisons and `ok`; no document keys), and the state lists `exemption.applied_to`. Index names and key prefixes are left out. `events.jsonl` records the wait (`flex_compaction_wait`, `flex_compaction_waiting`, `flex_compaction_ready`).

The gate reads `FT._LIST` and `FT.INFO` with `redis-py` over RESP3, using the profile's URI and `SSL_CERT_FILE`. It runs in the setup child and in the coordinator before each query; the coordinator still imports neither database engine. A RAM profile is not gated.

## Per-query diagnostics

Every query record also keeps what the SF1 Flex failure issues ([#696](https://github.com/redis/redis-adbc-driver/issues/696)–[#717](https://github.com/redis/redis-adbc-driver/issues/717)) could not name. These fields are additive; existing fields, timings and statuses are unchanged. See the [change record](../../docs/sdlc/changes/olap-query-diagnostics/spec.md).

- **`pass_order`:** an output folder is one pass.
  - `position` is 1-based.
  - `queries_before` lists, in order, the `query` of every record already in the folder's `queries.jsonl`, including coordinator failures that `supervise.py` appended. A focused `--query` run in a fresh folder is position 1 with an empty list.
  - `engines` is this query's engine order; DuckDB over Redis ADBC runs right after direct Redis ADBC.
  - The checkpoint carries the field, so a supervisor-written failure record keeps it.
- **`redis_warmup_execution_diagnostics` (direct Redis ADBC):** the worker sets the driver's [`adbc.redis.execution_diagnostics_file`](../../docs/execution-diagnostics.md) on the **warm-up** statement only.
  - The timed runs are not instrumented, so their samples stay comparable with earlier records. The driver's sampler writes the file once per second.
  - The sidecar is private, in the per-query mode-0700 directory. The coordinator reads it after the worker exits, whatever the outcome. A crashed or killed worker leaves the driver's last `running` sample, and that is what is recorded.
  - The record keeps a whitelisted copy:
    - `status` and `phase`, `worker_grant`, `processed_rows`, `matched_rows`, `redis_commands`, `redis_round_trip_worker_seconds`, `socket_read_worker_seconds`, `connection_read_bytes`, `connection_written_bytes`, `process_allocated_bytes_during_execute`, `process_heap_bytes`, `execute_elapsed_seconds` and `version`;
    - `plan`: `kind`, the driver's booleans, sizes and worker counts, and the join-order `inputs` (position, source and candidate rows, flags), `order` and `scope`;
    - `aggregate_metrics`: the partitioned-aggregate counters.
  - Literal-bearing plan values are reduced to structure:
    - `search_query` becomes `index_filter` (true unless empty or `*`), a residual expression becomes `residual: true`, and `pushed_limit` becomes `limit_pushed`;
    - column, sort, input-column and group-expression lists become counts;
    - `sql_limit`, `sql_offset`, names and every other string are dropped, apart from the driver identifiers `status`, `phase`, `kind`, `reason`, `source` and `strategy`.
  - The metrics cover execute, not Arrow fetch; the driver's [metric scope](../../docs/execution-diagnostics.md#metric-scope) applies. A sidecar that does not parse is `{"unreadable": "<reason>"}`. No field means the warm-up never reached execute.
  - A driver that rejects the option still runs the query, with the redacted message in `redis_execution_diagnostics_error`.
  - After a failed validation, the raw sidecar moves to the private `failed-artifacts/` folder with the engine's other files. It contains SQL literals; never publish it.
- **`duckdb_adbc_execution_diagnostics` (DuckDB over Redis ADBC; opt-in, #770):** a private profile can set `"duckdb_adbc_execution_diagnostics": true` (a strict boolean; absent means off).
  - **What the worker does.** It adds the driver option to `ATTACH`, naming a private directory in the per-query folder. The driver then writes one file per execution there: partition planning, each partition read, or a single-stream statement (see [the driver's database and connection option](../../docs/execution-diagnostics.md#database-and-connection-option)).
  - **Why it's off by default.** An ATTACH option lasts for the whole attachment, so it covers **the warm-up and the timed runs**, and `scope` says so. The direct route samples only its warm-up, to keep the timed runs comparable with earlier records. Leave this off for timings you will compare.
  - **Per run.** After each run, the worker moves that run's files into `run-<repeat>/` and records `runs[]`, one entry per run (`repeat` 0 is the warm-up). Each entry has `files`, `statuses` (counts by driver status, with `other` and `unreadable`) and `partition_reads` (the `stream_*` files). It also sums `processed_rows`, `matched_rows`, `redis_commands`, `redis_round_trip_worker_seconds`, `socket_read_worker_seconds`, `connection_read_bytes` and `connection_written_bytes`, and keeps `max_execute_elapsed_seconds`.
  - **No plan, phase, name or value reaches the record.** The raw files stay in the per-query folder and are removed with it. After a failed validation they move with the engine's other files into `failed-artifacts/`, under `duckdb_adbc-diagnostics/run-<repeat>/`. They contain SQL literals; never publish them.
  - **A failed or timed-out run** still records the files it left.
- **`duckdb_adbc_execution_diagnostics_unavailable`:** says why there is no `duckdb_adbc_execution_diagnostics`:
  - off by default (above);
  - rejected by an older driver at `ATTACH`, with the redacted message: the query then runs without the option;
  - opted in, but the worker returned no diagnostics.
- **Stage history and heap profiles (opt-in, #760):** a private profile can turn on the driver's [stage history and heap profiles](../../docs/execution-diagnostics.md#stage-history-and-heap-profiles) for one query's instrumented runs, without a rebuild. Both are off when absent, and `run_query` rejects a malformed value before any engine runs.
  - **Profile keys.** `"redis_execution_diagnostics_stages"` is an integer from 1 to 1000. `"redis_execution_heap_profile_dir"` is an absolute private directory; each query and engine writes to `<dir>/<suite>/<query>/<engine>/`, outside the per-query folder, so the profiles outlive it. The harness never removes them.
  - **Where they apply.** On direct Redis ADBC, the warm-up statement only, like its diagnostics file. On DuckDB over Redis ADBC, only with `duckdb_adbc_execution_diagnostics` on, as `ATTACH` options, so they cover the warm-up and the timed runs.
  - **What the record keeps.** `redis_execution_aids` or `duckdb_adbc_execution_aids` holds `stages`, `heap_profiles` and `heap_profile_files` (a count), never the path. The direct route's `redis_warmup_execution_diagnostics` adds `stages` (each with `stage`, `current`, `phase`, the sanitized `plan` and the counters) and `stages_dropped`, reduced like `plan`, and `heap_profiles: true`. A DuckDB-over-ADBC run's entry adds the `stages` and `stages_dropped` totals.
  - **An older driver** that refuses them still runs the query, with diagnostics but without the aids, and with the redacted message in `<engine>_execution_aids_error`.
  - Heap profiles name the driver's and Python's functions, not SQL values, but keep them private with the rest of the profile.
- **`<engine>_flex_tiers_before` (Flex profiles; `redis` and `duckdb_adbc`):** the coordinator samples `INFO keyspace`, `INFO Bigredis-Keyspace` and `INFO memory` with `redis-py` over RESP3 just before starting each Redis-backed engine. It does not call the management API.
  - Fields: `captured_utc`, `keys` (`db0`), `endpoint_used_memory`, `ram_objects` and `flash_objects` (the shard's `bigdb0` `ram=` and `disk=` counts), and `split_available`.
  - The two counts overlap. On the measured shard `ram` was `clean + dirty`, and a clean object also has a flash copy, so they do not add up to `keys`.
  - **Redis Software 8.8 Flex does not report the split through the database endpoint.** Its proxy answers no `Bigredis*` section, keeps only `keys`, `expires` and `avg_ttl` on `db0`, and scripts may not call `INFO`. There the record shows `split_available: false` with null counts; the harness never estimates them.
  - `endpoint_used_memory` is the endpoint's `used_memory`. On Flex it tracked the shard's RAM-plus-flash total, not its RAM tier.
  - A failed sample records only `captured_utc` and the exception type in `error`, and the query still runs. A RAM profile is not sampled.
- **External sampler (opt-in) for the split:** private `connection.json` may set `flex_tier_sampler` to a command, a list of strings run without a shell. `run_query` rejects a malformed value before any engine starts.
  - **When it runs:** on a Flex profile, right after the `INFO` sample and before each Redis-backed engine starts.
  - **How it runs:** stdin closed, stderr discarded, 30 s limit. It must print one JSON object (at most 64 KiB).
  - **What is kept:**
    - non-negative integer `ram_objects`, `flash_objects`, `ram_clean_objects`, `ram_dirty_objects`, `keys`, `used_memory_bytes` and `used_flash_bytes`;
    - timezone-aware `interval_start_utc` and `interval_end_utc`;
    - an identifier `source`.
    - Nothing else is copied, so a sampler cannot leak credentials into a record.
  - **Where it goes:** `<engine>_flex_tiers_before.sampler`, with the sampler's wall time in `seconds`. When the endpoint reported no split and the sample has both counts, the top-level `ram_objects` and `flash_objects` come from it, with `split_available: true` and `split_source: "external_sampler"`. An endpoint split wins (`split_source: "endpoint_info"`).
  - **Failures:** a failure records only `sampler.error` (`exited with code N`, `timed out after 30 s`, `output is not one JSON object`, `output is larger than 64 KiB`, or a launch exception type), and the query still runs.
  - **Reference sampler:** `flex_tier_sampler.py <private management.json>` reads the database's latest 1-second interval from the Redis Software management API (`GET /v1/bdbs/stats/last/<bdb_uid>`) and prints those fields. Example: `"flex_tier_sampler": ["python", "/harness/flex_tier_sampler.py", "/private/management.json"]`.
    - The file holds `url` (`https://host:port`), `username`, `password`, `bdb_uid`, optional `ca_file`, and optional `verify_tls`.
    - `verify_tls` defaults to true; false is accepted only for `localhost`, `127.0.0.1` or `::1`, such as the in-namespace client against the cluster's self-signed certificate. Keep the file owner-only, like `connection.json`.
    - The coordinator runs it as a separate process, so `run.py` still makes no management API call. Its counts are the management API's 1-second gauges (`bigstore_objs_ram`, `bigstore_objs_flash`, `bigstore_objs_clean`, `bigstore_objs_dirty`), so `interval_end_utc` says how old the sample is.

## Explicit client thread profile

Optional integer `client_threads` in private `connection.json` selects the native DuckDB and DuckDB-over-Redis thread setting. The default remains **4** for historical profile compatibility; explicit values from **1 through 32**, such as `16`, are accepted. Booleans, strings, fractional values and out-of-range counts are rejected before opening a DuckDB connection. A query-only/focused caller must retain the selected setting in its own preflight/provenance as well as its runtime resource allocation.

Setup metadata records `client_threads` and retains legacy `client_cpus` with the configured count. DuckDB worker provenance records only the numeric thread setting, alongside existing sanitized third-path fields. These are configured values, not measurements of effective CPU quota or host cores. The caller must independently verify the Linux client's CPU allocation and Redis driver's worker budget/GOMAXPROCS profile. This option does not configure Redis workers or alter the 8 GB DuckDB memory limit, statement timeout, data, isolation or validation rules. A 16-thread run is a separate resource profile; do not relabel or directly attribute differences from historical four-CPU runs to code alone.

## Focused execution

For a future authorized Q19 run, with its fixture already loaded and the unmodified SQL exported to the new output directory:

```sh
python run.py tpch --private /private --output /work/results-q19 --reuse-loaded --query 19 --include-duckdb-adbc
python report.py --input /work/results-q19/tpch --output /work/results-q19/Q19.md
```

The command above selects only Q19; do not invoke `supervise.py` for a focused run. Full suite execution is a separate explicit action; neither tests nor report generation starts it.

## Optional third engine

`--include-duckdb-adbc` adds `duckdb_adbc` records alongside `duckdb` and `redis`. DuckDB uses Query.Farm's `adbc_scanner` to attach a read-only Redis catalog using the same installed native library and `db_kwargs` as the direct route. It opens no local source database. Unmodified SQL runs after `USE r.public` (or the configured default schema). Whole-query remote pushdown is disabled with `query_pushdown false`; DuckDB plans joins/aggregates, while scan filter/projection delivery remains extension-dependent. This is not an `adbc_scan` wrapper executing the whole query as remote Redis SQL.

The signed Query.Farm repository supplies an extension for the installed DuckDB ABI. `ADBC_SCANNER_EXTENSION` can explicitly select a trusted matching local build; that opt-in allows unsigned extensions. A missing binary, unsupported option or attach failure is recorded, never replaced by native DuckDB. Driver and Query.Farm telemetry are disabled. Public records include extension version and native-library SHA-256, excluding paths/credentials. See [upstream v2.0 documentation](https://github.com/Query-farm/adbc_scanner/tree/v2.0) and [driver integration](../../docs/duckdb.md).

Private `connection.json` may opt into a compatible custom scanner with
`"duckdb_adbc_scan_threads": 16` (integer 1–1024). The default is **1** and omits
`scan_threads` from ATTACH entirely for released-scanner compatibility. Values
above one add that scanner option alongside `READ_ONLY` and
`query_pushdown false`; unsupported extensions fail without a serial retry.
This setting is independent of `client_threads` and Redis driver options such as
`db_kwargs["adbc.redis.partition_count"]`, which are forwarded unchanged.
Provenance records numeric `requested_scan_threads`; effective readers and
partition concurrency require separate verification.

Scanner revision `ec1f2c2c06` (Query-farm/adbc_scanner#22 as merged on
2026-11-29) and later removed `scan_threads`. They read this `READ_ONLY`,
autocommit attachment through Redis partitions automatically. Concurrency is
bounded by `client_threads` and the forwarded `adbc.redis.partition_count`
(default 8). With those builds, keep `duckdb_adbc_scan_threads` at 1: a larger
value passes `scan_threads` to the Redis driver, which rejects the unknown
option and the attach fails. Values above one apply only to the superseded
PR #22 candidate build used for earlier recorded runs. Results from the default
profile are therefore single-stream for revision `98ff0a39fc` and partitioned
for `ec1f2c2c06` or later; compare them only with the recorded `extension_version`. A matching custom build
that needs the already imported DuckDB runtime's symbols may separately opt into
`"duckdb_adbc_global_symbols": true` (default false). It requires
`ADBC_SCANNER_EXTENSION`, promotes only the loaded `_duckdb` module before LOAD,
and records only boolean `custom_scanner_global_symbols`, never library paths.
The official released-scanner profile and direct Redis worker are unaffected.

A live six-row smoke check on Redis Software with verified 4× QPF matched direct Redis ADBC for grouped exact decimals, duplicates and NULLs. DuckDB's plan showed an ADBC table scan, filter delivery, and local hash aggregation. It used DuckDB 2.0.1 and scanner revision `98ff0a39fc`. SF1 results are separate evidence, not inferred from this smoke test.

## Worker memory isolation

By default every child (setup, engine and validator) shares the client cgroup with the coordinator and `supervise.py`. A worker that exhausts that limit can then get the coordinator OOM-killed as well, losing the query record ([#660](https://github.com/redis/redis-adbc-driver/issues/660)). This is most likely when the worker's memory is charged to the cgroup but not to its own resident set, for example result files on a tmpfs.

Optional integer `worker_memory_limit_bytes` in private `connection.json` (at least 16 MiB) runs each child in its own cgroup v2 leaf with that `memory.max` and `memory.oom.group` enabled. On first use, the coordinator moves every process in the client cgroup, including the supervisor, into a sibling `olap-harness` leaf. A worker OOM is then confined to that worker's leaf: the coordinator survives and records `worker_failed`. To keep results comparable with earlier runs, set it to the historical client limit (8 GiB is `8589934592`). Then give the client container at least 256 MiB more than that, for example `--memory 8448m --memory-swap 8448m`. The harness refuses to start when the tightest client limit leaves less headroom than that. It also refuses without cgroup v2, on a host's root cgroup, and when `/sys/fs/cgroup` is read-only. Docker mounts it read-only by default. Use `--privileged`, or `--cap-add SYS_ADMIN` and `mount -o remount,rw /sys/fs/cgroup` where the host's security profile allows the remount. Use only a disposable, dedicated client container, because the harness rearranges its cgroup.

Each engine record keeps the client-level `oom_kills_delta`. It adds `memory` with `isolation`, the leaf's `limit_bytes`, its own `oom_kills`, and `peak_bytes` (`memory.peak`, which includes page cache). Validator leaves are reported in `<engine>_validation_memory`. The peak is a cgroup measurement, not a driver heap profile. Without the setting, records show `"memory": {"isolation": "shared"}` and metadata says the cgroup is shared. Memory a dead worker leaves behind, such as tmpfs files, still counts against the client limit until the coordinator deletes it. Keep `/private` on disk, or add headroom for the DuckDB reference result.

## Checks

```sh
python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py' -v
```

The worker-OOM containment test runs only when explicitly enabled. It rearranges its cgroup, so run it only inside a disposable container. CI runs it with:

```sh
docker run --rm --privileged --memory 512m --memory-swap 512m --shm-size 256m -e OLAP_HARNESS_CGROUP_TESTS=1 -v "$PWD:/src:ro" -w /src/benchmarks/olap-release python:3.14-slim python -m unittest -v test_isolation.WorkerMemoryCgroupTests
```

`test_diagnostics.py` covers the per-query diagnostics:
- the sidecar whitelist, including that literals, names, index queries and LIMIT values never reach a record;
- the endpoint's and the shard's `INFO` formats, and sampling errors;
- in real child processes, warm-up-only instrumentation, a crashed worker's last sample, an option refusal and an unreadable sidecar;
- sampling just before each Redis-backed engine on Flex only, and `pass_order`;
- the `flex_tier_sampler` hook with real sampler processes: the whitelist, which split wins, each failure mode, and option validation.

`test_flex_tier_sampler.py` covers the reference sampler with a fake opener: request URL and authentication, metric mapping, TLS rules, and that credentials never reach its output.

`test_flex_compaction.py` covers the Flex gate with synthetic RESP3/RESP2 `FT.INFO` replies and a fake clock: uncompacted, cycle-only, restart and missing-metric states, table mapping, the bounded wait, setup refusal, the per-query recheck and record provenance. Its exemption tests also cover the exempt-index probes: the point-term value read from the row HASH, the content-loading comparison with its immediate refusal (from the 2026-12-01 restart's replies), and probe failures that name their cause. `test_supervise.py` runs `supervise.py` against a stub coordinator: a query that fails before writing a checkpoint gets a current-harness failure record, and later queries still run. `test_provenance.py` loads an SF 0.1 TPC-H source with a `REDIS_ADBC_LIBRARY` override through the package's real `_driver_path`: the metadata gets the true scale, the library's name and SHA-256 and the GetInfo answer, a source loaded without its scale factor is refused, and both Redis routes, the DuckDB worker and `supervise.py` carry the same values. Nine synthetic-adapter tests use real child processes without database queries: distinct PIDs/import isolation, crash attribution, missing references, mismatch/no-ratio, validator timeout, private cleanup, output reuse refusal, credential redaction, bounded multi-pass sorting, truncation and separate third-path reporting. `test_failed_worker_keeps_its_stderr_privately` crashes a synthetic Redis worker, once with an exit code and once with SIGABRT, after it writes a trace with a SQL literal to stderr. Its stderr is then kept only in `failed-artifacts/`, and the record names it without the text. `test_worker_stderr_keeps_its_head_and_tail` covers the size bound and empty or missing stderr. `ReferenceCorrectionTests` and three of those process tests cover the Q78 reference correction with the two SF1 tie rows: the rule, the cells it must leave alone, that it applies to the reference only and to the `redis` engine only, that a wrong ratio still fails, and the record and metadata fields. Related harness issues: [#596](https://github.com/redis/redis-adbc-driver/issues/596) and [#660](https://github.com/redis/redis-adbc-driver/issues/660). Historical OOMs from a shared worker cannot establish the Redis driver's isolated memory requirement.

## Focused live follow-up

See [Q19 follow-up](Q19-FOLLOWUP.md) for the isolated SF1 measurements: direct Redis ADBC validates, while the third-path Q19 warm-up hit the 60-second deadline. [#599](https://github.com/redis/redis-adbc-driver/issues/599) closed on 2026-11-24 on 10% subset results after [PR #637](https://github.com/redis/redis-adbc-driver/pull/637); the SF1 third-path rerun is still pending in [#648](https://github.com/redis/redis-adbc-driver/issues/648). Full suites remain stopped.


## Optional PostgreSQL and ClickHouse comparisons

`--include-postgresql --include-clickhouse` on `run.py` or `supervise.py` adds
those engines after direct Redis. The default engine set is unchanged. Install
`adbc-driver-postgresql`, `clickhouse-connect`, `psycopg[binary]` (loading only)
and `sqlglot`. The private `connection.json` supplies `postgresql_uri` and a
`clickhouse` dictionary accepted by `clickhouse_connect.get_client`; do not
publish the file. The caller provides fresh dedicated servers in the same Linux
network namespace. No table is dropped or truncated automatically.

Setup loads the same source data, verifies every table count, creates PostgreSQL
B-tree indexes on source key/sk and DATE columns, and runs ANALYZE. ClickHouse
uses Nullable source types, exact Decimal precision/scale and MergeTree tables
with `ORDER BY tuple()`. These are explicit baseline profiles, not claims of
optimal tuning. PostgreSQL NUMERIC results arrive as Arrow text: conversion to
Decimal uses the PostgreSQL field type metadata, never string-content guessing.

SQLGlot exports dialect translations to `queries/postgresql/` and
`queries/clickhouse/`; the original SQL is unchanged. Translation is outside the
timer. Each adapter then uses the same four executions and separate digest-checked
validator as existing engines. Timing includes full Arrow fetch and Python row
materialization. PostgreSQL uses ADBC COPY, four parallel workers per gather,
64 MB work_mem and JIT off. ClickHouse uses HTTP Arrow without compression,
four threads, an 8 GiB query memory limit, a 60-second execution limit, disabled
query result cache, SQL-compatible NULLs for joins and empty aggregates.
The existing narrow Q78 reference correction also applies to PostgreSQL numeric
semantics and is recorded explicitly. Output ordering and exact Arrow type
identity remain outside the multiset validator's scope. Product-specific
capability failures or value mismatches stay visible and never receive ratios.


The comparison export also makes two explicit dialect coercions: ClickHouse
`/` gets a Float64 numerator to preserve DuckDB floating division instead of
truncating Decimal quotients; PostgreSQL two-argument ROUND gets a NUMERIC
input because PostgreSQL has no ROUND(double precision, integer) overload.
The ADBC COPY adapter removes the terminal statement delimiter before execution.
All exported SQL is retained for review, with these changes outside timing.

SSB source preparation now rejects a fractionally scaled calendar. The current
SSB generator's fixed calendar spans 1992-01-01 through 1998-12-31 inclusive
(2,557 days); generate only that fixed date dimension separately from the
SF 0.1 fact/dimension generation. Older results using a 2,556-row calendar or a
fractionally truncated calendar are different source profiles.


ClickHouse additionally uses `group_by_use_nulls=1` for SQL ROLLUP NULLs and
`allow_lossy_numeric_supertype=1` to give mixed Decimal/Float64 expressions a
common floating type, as DuckDB does. Unquoted identifiers are folded to lower
case and source columns are qualified using the complete source schema to
avoid ClickHouse's alias substitution and case-sensitive resolution. SQL sample
standard deviation is translated with an explicit `COUNT(value) > 1` guard;
one-row groups return NULL rather than ClickHouse's NaN. The scalar aggregate
guard is not applied to window expressions. These are generic dialect rules,
not query-specific result substitutions.

Query records now retain all four result-file sizes and SHA-256 hashes, the
number of validated executions, and each worker's observed CPU affinity and
client cgroup memory limit. Hashes identify the private typed files that the
validator consumed; cross-engine file hashes need not match because Python
physical types and SQL row order can differ. The multiset validator decides
value equivalence. The supervisor's outer deadline scales to the selected
engine count while preserving the earlier default deadline.

For the complete saved cloud workflow, see [repeat the EC2 comparison](ec2/README.md):
private configuration, creation-time ownership tags, pinned engines/dependencies,
source/build setup, full SF 0.1 runs, verified collection, and owned-resource
termination. Results for the 2026-12-07 run are
[here](results/sf01-ec2-four-databases-2026-12-07/README.md).

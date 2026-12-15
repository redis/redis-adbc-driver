# Matched Redis Arrow and PostgreSQL wide exports

The subsequent [driver profiling follow-up](PROFILE.md) reaches 2.42–2.44 seconds on fresh dedicated hosts; this report preserves the earlier module experiment and its actual settings.

Completed December 14, 2026 (UTC receipts extend into December 15). The one-pass module candidate reduces complete Redis export time by 52% against the legacy reader on the **same binary and data**. PostgreSQL remains about 2.2× faster.

| Path, median seconds | Host A | Host B |
|---|---:|---:|
| Redis Arrow, one-pass module candidate | 3.0067 | 3.0546 |
| Redis Arrow, legacy reader control | 6.2712 | 6.3517 |
| PostgreSQL ADBC, primary comparison | 1.3439 | 1.3613 |
| PostgreSQL ADBC, legacy-control campaign | 1.3445 | 1.3679 |

The primary and legacy-control campaigns each contain 28 fully validated exports (24 measured, four warmups). Redis returned 100,000 rows through 391 HASH IPC pages, 49 wire batches and 168,685,048 module IPC bytes per export in both modes. See the [primary audit](results-ec2-2026-12-14/final-audit.json), [control audit](results-ec2-2026-12-14/fallback-audit.json), and [identity/transport comparison](results-ec2-2026-12-14/comparison-audit.json). This is a development module candidate, not a released performance claim.

The fixture is the unchanged [December 8 deterministic generator](../../table-modes/slide4_live.py): 100,000 rows and 105 columns. The new measurement compares managed Redis ADBC with `adbc.redis.backend=arrow` against PostgreSQL ADBC. It does not reuse the historical December 8 timing samples.

## Method

Two dedicated Arm64 EC2 m7g.2xlarge hosts each run both engines. Engine order alternates, with one warmup and six measured full exports per engine per host. The same explicit-column `SELECT` returns every row and column; there are no filters, aggregates, joins, limits or timed sorting. Both paths use ADBC and produce typed Arrow IPC files with output batches of at most 4,096 rows. PostgreSQL uses its binary COPY path with a 4 MiB batch-size hint. Its wire-page boundaries can differ from Redis's.

The primary clock includes a fresh spawned worker's startup/imports, source schema read, connection opening, SQL execution, complete Arrow fetch, IPC file output, connection close and worker shutdown. Fixture generation, loading, PostgreSQL `ANALYZE`/`CHECKPOINT`, and independent result validation stay outside timing. The secondary execute/fetch/IPC measurement excludes startup and connection opening and must not be substituted for the primary clock.

Every export must match all 105 Arrow field names/types and all 10.5 million values, including duplicate multiplicity. Validation sorts by the fixture's unique `id` outside timing, then compares the complete table. Redis must report all 100,000 scanned rows, positive module IPC bytes, HASH IPC pages and wire batches. A backend option alone is insufficient proof. Failed trials stop the campaign and are retained privately; a failed timed trial is never replayed or included as successful.

Redis Software RAM has one 4 GiB noeviction primary with active verified 4x QPF, six Search workers, mnp routing and 32 connections. The management configuration is rechecked before every export and after completion. Both database servers use CPUs 0–3; the client uses CPUs 4–7 and a 4 GiB memory limit. Redis Software has a 16 GiB container limit, PostgreSQL 8 GiB. These are explicit resource profiles, not equal-memory or equal-cost configurations.

The Linux client and PostgreSQL share Redis Software's Linux network namespace. Redis uses authenticated RESP3 and verified TLS; PostgreSQL uses its local wire protocol without TLS. No timed data travels through a Docker published host port. The local-disk IPC write is timed; durable `fsync` is not requested. The table fits in memory and the measurements are warm, single-client exports.

## What PostgreSQL actually executes

After all exports, we captured `EXPLAIN (ANALYZE, BUFFERS, SERIALIZE NONE/BINARY, FORMAT JSON)` separately: one warmup and three measured executions per mode. The plan is a single **Seq Scan**, with no index, join, aggregation or parallel Gather. It returns 100,000 rows; all 12,544 heap blocks are shared-buffer hits, with zero reads and no temporary I/O.

| Diagnostic median, milliseconds | Host A | Host B |
|---|---:|---:|
| Execution, serialization disabled | 13.531 | 13.454 |
| Execution including binary serialization | 520.562 | 514.899 |

These diagnostics exclude network transfer and client IPC output and are **not** comparable to a complete export clock. The matched full PostgreSQL export is 1.34–1.36 seconds. Its ADBC driver uses binary `COPY (SELECT …) TO STDOUT`; there is no Python row-to-Arrow loop. PostgreSQL is reading a row store here. See the actual [host A plan](results-ec2-2026-12-14/final-wide-a-postgres-execution.json), [host B plan](results-ec2-2026-12-14/final-wide-b-postgres-execution.json), [EXPLAIN documentation](https://www.postgresql.org/docs/18/sql-explain.html), and [ADBC PostgreSQL driver](https://arrow.apache.org/adbc/main/driver/postgresql.html).

The useful idea is to amortize work over a row/batch. Redis's 106-field row HASHes use listpack encoding. Repeated field searches traverse the same compact row. Extending the existing 12-field direct reader with chunks alone stayed around 6.3 seconds. The final module instead binds requested names once per request, scans a dense bounded HASH once, retains requested values, then resolves missing slots with bounded HashGet calls. It preserves native HMGET authorization, exact NULL/binary values, duplicates, wrong-type behavior and ownership. Sparse hashes, field expirations and unavailable optional APIs use the bounded fallback. Narrow predicate-first staging is unchanged.

The [exact module patch](results-ec2-2026-12-14/module-wide-read.patch) applies to `d109dfbea6a12ff922a21add87cf27754fa74e1a`; the driver is unchanged at pulled revision `3538ccb4a54e6349f726308f52379b886e68ebe8`. Loaded binary and source hashes, Software/QPF gates, 12/13/24/25/105/512-field regressions, field expiration and ACL denial/grant checks are recorded for [host A](results-ec2-2026-12-14/wide-a-verification.json) and [host B](results-ec2-2026-12-14/wide-b-verification.json). The module Go race regression and `go vet ./...` passed on both hosts; final protocol/ACL checks had no skips and removed their temporary resources.

A separate module-only diagnostic attributed 1.36 seconds to HASH reads versus 0.092 seconds to IPC construction; its boundary differs from the primary export. Further work should target typed batch conversion and preserve producer/consumer overlap. Redis still converts stored decimal/text bytes through driver values into typed Arrow. Adding an index cannot avoid transferring every selected value in this query.

## Historical table-mode results

The prior root README table is preserved here with its original December 8 environment and timing contract: Redis had a 4 GiB limit; each median used three measured trials after one warmup. The clock included full fetch and conversion to a typed Arrow table. PostgreSQL used psycopg followed by conversion of fetched rows to Arrow. These are not matched ADBC/IPC-output controls for the new campaign.

| Historical path | Median seconds |
|---|---:|
| Redis Arrow ADBC, live | 12.555 |
| Redis Arrow ADBC, managed | 5.829 |
| Redis Arrow ADBC, unmanaged | 7.101 |
| Redis client, Search cursor and pipelined `HMGET` | 18.107 |
| PostgreSQL full-table `SELECT`, psycopg | 2.345 |

The raw Redis client path includes Search cursor iteration, pipelined row replies and client conversion; its 18.107 seconds does not isolate Redis execution time. See the [original fixture/server/methodology record](../../table-modes/slide4-live-ec2-2026-12-08/README.md#fixtures-validation-and-timing-boundaries) for the actual historical settings. The new Arrow comparison uses its own verified Software 4x QPF gates.

## Retained experiments and limitations

Five campaigns produced 140 validated exports, including 120 measured samples. All actual source revisions and hashes remain in the per-host JSON; older campaigns are not same-binary controls for the final module.

| Experiment | Redis median A / B, seconds | Outcome |
|---|---|---|
| Original checkout/module | 6.274 / 6.313 | Historical starting point; [audit](results-ec2-2026-12-14/baseline-audit.json) |
| Bypass driver row prefetch | 7.538 / 7.586 | Rejected: removing overlap regressed exports; [patch](results-ec2-2026-12-14/rejected-driver.patch), [audit](results-ec2-2026-12-14/rejected-driver-audit.json) |
| Pulled driver + chunked module reads | about 6.3 / 6.4 | Rejected as insufficient; [patch](results-ec2-2026-12-14/rejected-module-chunks.patch), [audit](results-ec2-2026-12-14/rejected-module-chunks-audit.json) |

The old driver experiment's focused tests passed, with the opt-in prefetch screen test skipped because its query setting was absent. Its archived regression checks an experimental path choice and is not a final invariant. Initial provisioning/setup failures occurred before loading/timing and are retained as sanitized evidence. Original baseline metadata collection failed after all 14 exports; metadata alone was recovered, without replaying samples. No failed timed export was retried. CPU profiles are private because they can contain operational details.

Results cover warm, in-memory, single-client managed exports on Arm64, not cold reads, network-separated clients, concurrent workloads, other table modes or 100-million-row ClickBench. Resource budgets and TLS differ as stated above. The final module changes are in a separate checkout; no driver core behavior change is retained.

Both instances were terminated and their owned root volumes verified absent. The [cleanup and cost receipt](results-ec2-2026-12-14/cleanup.json) records the compute cost upper bound; storage/network/taxes are excluded. Existing network and IAM resources were preserved.

## Replay

Provision two dedicated Ubuntu 24.04 Arm64 hosts only after verifying the current company naming and ownership-tagging policy. Apply required creation-time tags to instances, storage and network interfaces. Use encrypted delete-on-termination roots and a bounded automatic termination fallback. Keep configuration, policy references, owner values, credentials, host identifiers and all Arrow data outside Git. The existing [EC2 lifecycle helpers](../../olap-release/ec2/runner.py) provide tagged creation, ownership checks, bounded SSM upload and command receipts; their default three-suite run is a different workload.

On each host, place an owner-only `config.json` in a new private root using the fields in the [existing configuration example](../../olap-release/ec2/config.example.json), plus `root`, `prefix`, `suite`, `driver_version`, and generated `credentials.admin`, `credentials.redis`, `credentials.postgresql`. The `arrow_scan` object records `module_revision`. Put the module source snapshot at the pinned base revision under `arrow-module/`, apply `results-ec2-2026-12-14/module-wide-read.patch`, and retain that exact patch as `module.patch` in the private root; put [prepare.sh](prepare.sh), [requirements.txt](requirements.txt) and [Dockerfile.client](Dockerfile.client) under `ec2/`, and [benchmark.py](benchmark.py) under `harness/`. Pin public Redis and PostgreSQL images by digest and the driver/module by full source revision. Do not copy actual private configuration into the repository.

```sh
bash "$BENCH_PRIVATE/ec2/prepare.sh" "$BENCH_PRIVATE"
# Require fixture-ready and successful preparation before timing.
bash "$BENCH_PRIVATE/ec2/run.sh" "$BENCH_PRIVATE"
```

Deploy [run.sh](run.sh) to `ec2/run.sh` before invoking it. Preparation uses `make -C go redis-up` and verifies the Software/QPF fixture. The worker refuses to overwrite results. Collect only sanitized evidence, verify both instances terminated and their owned storage disappeared, and retain private operational receipts. Record actual resource settings, software versions, build hashes and deployment cost with the results.

For the legacy control, retain the same loaded fixture, library and module binary. Outside timing, set `arrow.direct-hash=no` through the owned native shard administration path; run `run.sh PRIVATE_ROOT fallback`, then restore `arrow.direct-hash=yes`. Verify both settings and record loaded module hashes. This administrative control must stay private; it is not a client option. The archived rejected driver candidate is unnecessary for replaying the final comparison.

Audit the two sanitized result files and run the offline evidence checks:

```sh
python3 audit.py HOST_A.json HOST_B.json
python3 -m unittest discover -s benchmarks/wide-transfer/arrow-postgresql -p 'test_*.py'
```

See the [intent](../../../docs/sdlc/changes/wide-arrow-postgresql/intent.md), [specification](../../../docs/sdlc/changes/wide-arrow-postgresql/spec.md) and [plan](../../../docs/sdlc/changes/wide-arrow-postgresql/plan.md).

## Final checks

All five two-host evidence audits passed, including final/control identity and transport counts. Offline audit tests passed (two tests, including rejection of eight malformed-evidence cases); Python compilation, shell syntax, both repositories' diff whitespace checks, local documentation links and a private-value/identifier scan passed. The final module regression source is [archived alongside its patch](results-ec2-2026-12-14/module-wide-hash_test.go). Source changes in the companion module remain uncommitted for review; no merge, release or PR is implied.

# Driver bottleneck investigation

Investigated 2026-12-07 against measured driver source
`4a641e2f6c42399db0e828330508bca47752e2bd`. This is a saved-evidence and source-code
investigation, not a new benchmark or a claim of implemented speedups.

## Measured scope

The driver executes much of the relational work in Go over Redis HASH data.
The evidence points to excessive row movement, command processing and temporary
representation creation, rather than the final Arrow result size. The native
database baselines avoid moving their intermediate rows through this client SQL
executor. DuckDB additionally runs embedded and uses vectorized execution.
These profiles differ in resource allocation; the ratios describe this run only.

| Suite | Redis / DuckDB | Redis / PostgreSQL | Redis / ClickHouse | Warm-up Redis commands | Warm-up RESP read / write | Warm-up allocations |
|---|---:|---:|---:|---:|---:|---:|
| SSB | 52.17x | 14.60x | 15.61x | 755 | 38.1 / 0.5 MB | 0.86 GB |
| TPC-H | 162.35x | 29.00x | 55.76x | 5,415,137 | 801.7 / 1,191.1 MB | 22.76 GB |
| TPC-DS | 87.98x | 2.73x | 23.41x | 15,780,801 | 1,846.0 / 3,761.7 MB | 57.36 GB |

Ratios use sums of per-query timed medians. Counters sum one instrumented warm-up
per query and cover ExecuteQuery, not necessarily a lazy stream's entire fetch.
Allocations are cumulative process allocation traffic, not peak resident memory.
RESP bytes can include concurrent connection maintenance and exclude TLS framing.
Commands are individual commands, including pipelined commands, **not network
round trips**. Redis wait is summed worker time including pool wait and decoding;
it is neither server CPU nor a percentage of query wall time. Diagnostics store
the last plan/phase, not a complete operator tree. Timed runs have diagnostics off.

## 1. Row-wise HASH transport and insufficient early reduction

TPC-H Q1 takes 6.156 s (timed median), returns four rows, and its warm-up reads
591,856 source tuples with 591,970 commands, 177.1 MB received, 121.8 MB sent and
6.38 GB allocated. Its plan explicitly records `server_source_tuples=false`,
`partial_groups=true`, ten row-scan partitions and no compact tuples. Final merge
is approximately 7 ms and spill writes only 14,235 bytes. Final merge and disk
spill volume are not persuasive primary targets for this query.

`store.go:fetchHashCommands` already pipelines but
`queueHashFetchCommands` still builds one independent HMGET and argument array per
row, repeating keys and field names. `scan_hash_slices.go:fetchRowSlices` is an
existing positional path; generic fetches still construct string maps.
Pipelining more commands alone does not eliminate this protocol/allocation work.

**Priority:** prototype a bounded, projected batch read for immutable managed
rows using a registered read-only Redis Function, partitioned by cluster slot.
Send the field list once per batch and return positional tuples. Benchmark this
against existing pipelined HMGET before adopting it: a function can serialize
work and monopolize a shard. Retain row identity/deletion checks, snapshot
visibility, ACL behavior, cancellation, reply-size limits and per-command errors.
Do not use a blanket Lua scan or change authoritative HASH storage.

In parallel, reduce the number of rows required: selective dimension-key
semijoins, exact predicate/projection pushdown, and partial aggregation before
large joins where multiplicity and SQL semantics permit. Existing star, snowflake,
CTE-pushdown and shared-scan implementations mean this requires identifying their
specific refusal paths, not introducing a second generic mechanism blindly.

## 2. Per-row decimal and aggregate serialization work

`partitioned_aggregate.go:tupleAggregateShape` deliberately sets `p.server=false`
for partial groups. Exact decimal SUM/AVG state is client-side; plain Search
floating reducers are not an exact replacement. `indexAggregate` also requires
simple column arguments, so Q1's arithmetic SUM expressions cannot use it.

The RAM row-scan path constructs a Value slice per row, then `tuple` builds an
evaluation map, group keys and encoded string/null slices. Decimal partials are
encoded as strings; `addDecimalPartials` parses them back into big integers.
Spill buffers sort/combine afterward. The Flex-only early combiner still builds
a spill tuple per row, so merely enabling it on RAM would leave much of this work.
`aggregateInputs` compiles a shared expression DAG only for integers; decimal
arithmetic in `eval.go` allocates big.Int results.

**Priority:** aggregate decoded positional inputs directly into bounded typed
per-worker group states. Keep decimal accumulators in unscaled exact form;
serialize only on a group flush/spill. Compile repeated deterministic decimal
expressions (Q1 shares price/discount inputs), with checked fixed-width fast
paths and exact big-integer fallback. Preserve scale, overflow, NULLs and error
evaluation behavior. Reuse existing combiner/merge proofs rather than weakening
precision for benchmark speed. This is the best focused first implementation.

Longer term, exact scaled-integer server partial reducers need explicit range,
precision and visibility proofs. Search doubles must not silently replace exact
decimals or large integers. Redis also documents substantial per-record costs
for FT.AGGREGATE LOAD; pushing an entire row load into Search is not automatically
a solution.

## 3. Joins, intermediate materialization and serial selective paths

TPC-H Q9: 4.683 s, 858,178 commands, 88.8 MB read and 2.87 GB allocated, producing
175 rows. TPC-DS Q4: 5.224 s, 757,545 commands and 4.38 GB allocated, producing one
row; the last recorded plan includes six in-memory CTE inputs with residual
filters. These indicate substantial intermediate work, but do not prove
repeated CTE evaluation or a bad join order without operator-level tracing.

SSB is different: only 755 total commands, with all 13 warm-ups recording zero
additional query-worker grants. A zero grant does not imply no Go goroutines or
no Search threads. `scanParallelStarFacts` admits broad direct facts and selected
proven candidate paths; selective paths may stay serial. SSB Q4.3 takes 0.860 s
despite only 0.60 MB received; its warm-up has 0.845 summed Redis-wait seconds.
This case needs server profiling of candidate/TAG query work, not a conclusion
that bandwidth alone explains the suite.

**Priority:** expose admission/refusal reasons and trace rows/bytes per input and
operator. Then cost candidate retrieval against directory scans; consider
parallelizing already-discovered candidate batches under the existing worker
budget. Tighten semijoin filtering, carry projected typed columns through joins,
and postpone wide row materialization. Extend CTE reuse/pushdown only for shapes
shown to dominate. Preserve duplicate join multiplicity and outer-join NULLs.

## Why 4x QPF did not remove the gap

The saved pre/postflight proofs establish active 4x QPF. That accelerates eligible
Search work; it does not turn the Go relational executor, decimal arithmetic,
HMGET command stream or snapshot-directory processing into a parallel columnar
database. Some large queries did use four driver workers and were still slow.
The Linux client shared the Software server network namespace; this was not the
known macOS published-port transport path. TLS overhead is possible but unprofiled.
No evidence here justifies disabling TLS, snapshot correctness, validation or
raising connections as the main fix.

## Controlled optimization sequence

1. On dedicated EC2 Redis Software with freshly verified active 4x QPF, retain
   frozen SF 0.1 fixtures and capture Go CPU/alloc profiles, GC/CPU usage,
   per-command counts **and pipeline counts**, and safe Search FT.PROFILE output.
   Add full operator timing/refusal reasons: current diagnostics cannot attribute
   server CPU, Go CPU, GC, TLS or transport individually. Keep raw profiles private
   until reviewed for operational information. No SF 1/SF 10 runs.
2. First use TPC-H Q1 to A/B typed exact partial-group accumulation; retain
   pipelined HMGET unchanged to isolate the CPU/allocation improvement. Compare
   full fetched results, allocations, bytes and medians.
3. Separately A/B bounded projected batch reads on Q1/Q9 and TPC-DS Q4/Q76.
   Count actual pipelines/round trips and measure server latency/CPU so reduced
   command counts do not hide increased shard blocking.
4. Use SSB Q4.3/Q4.1/Q3.1 to test candidate planning and serial-path parallelism.
   Use TPC-DS Q14/Q23/Q78 to trace and reduce intermediate data. Start with one
   optimization at a time; do not predict multiplicative speedups.
5. Re-run all 134 queries, all four outputs per query, on both frozen and changed
   drivers. Require unchanged validation and supported semantics. Report every
   regression; do not claim a speedup from diagnostics alone.

No live Redis tests, EC2 provisioning or driver behavior changes were performed
for this investigation. All previous EC2 resources remain terminated.

## Reproduce this analysis

From the repository root:

```sh
python3 benchmarks/olap-release/diagnostic_summary.py \
  benchmarks/olap-release/results/sf01-ec2-four-databases-2026-12-07
```

Evidence: [SSB](ssb/queries.jsonl), [TPC-H](tpch/queries.jsonl),
[TPC-DS](tpcds/queries.jsonl), [method](README.md), [results](RESULTS.md).
Code: [HASH commands](../../../../go/store.go),
[aggregate tuples](../../../../go/partitioned_aggregate.go),
[integer input DAG](../../../../go/aggregate_inputs.go),
[parallel admission](../../../../go/join_stream_parallel.go).

External primary references:
[DuckDB vector execution](https://duckdb.org/docs/current/internals/vector),
[Redis aggregate LOAD and SORTABLE costs](https://redis.io/docs/latest/commands/ft.aggregate/).

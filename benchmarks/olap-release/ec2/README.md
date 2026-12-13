# Repeat the SF 0.1 EC2 comparison

The saved scripts run SSB (13 queries), TPC-H (22), and TPC-DS (99), each on its
own dedicated EC2 host, against native DuckDB, Redis ADBC, PostgreSQL ADBC and
ClickHouse Arrow. Only SF 0.1 is generated/tested. Redis Software RAM uses one
primary shard, active verified 4x QPF, six Search workers, mnp routing, 32
connections, authenticated RESP3, and verified TLS.

Use [runner.py](runner.py) for provisioning, bootstrap, progress, public artifact
collection and termination. [prepare.sh](prepare.sh) installs/builds the pinned
engines and driver, prepares the source, verifies QPF, and starts the existing
isolated harness. [export.py](export.py) performs a fresh post-run QPF/RESP3/TLS
readback and exports only whitelisted evidence. The Python
[requirements](requirements.txt), [client Dockerfile](Dockerfile.client), driver
commit, public server-image digests, SSB query-tools commit and SSB generator
commit are retained. Host OS package updates can still change; every run records
its actual environment. This is workload/profile reproducibility, not a promise
of identical machine images or timing.

## Private configuration

The example pins the merged #892 driver with the canonical go-redis dependency. To
reproduce its frozen baseline, set `driver_revision` explicitly to
`4a641e2f6c42399db0e828330508bca47752e2bd` before provisioning.

Before provisioning, follow the repository's current company naming and
ownership-tagging instructions in [AGENTS.md](../../../AGENTS.md). Verify the
current policy, owner value, and owner-identifiable resource name. If the
applicable policy requires a team tag, supply the verified team value and
approved-team list. The script requires a private policy reference and a
verification timestamp within 24 hours. These fields record caller
verification. The runner applies ownership tags to instances, root volumes,
and network interfaces in the creation request.

Copy [config.example.json](config.example.json) outside the repository. Replace
every placeholder, including the policy timestamp/reference and ownership tags.
Use your existing approved subnet and restricted security groups with outbound
HTTPS access. Hosts need outbound package/container access and must register
with AWS Systems Manager; choose an existing appropriately scoped SSM instance
profile or use verified organization default host management. Remove the
`ssm_instance_profile` placeholder only when the latter has been verified.
No SSH access, new VPC, security group creation or IAM-policy changes are needed.
Use an Ubuntu 24.04 ARM64 AMI for the default m7g.2xlarge profile.

State, host identifiers, credentials, command receipts and source data remain
outside Git. The controller refuses a private-state directory inside the
repository. Host credentials are generated per suite, never printed by the
runner, and stored in owner-only private configuration. The public example
contains only placeholders and public image/source digests.

## Commands

Use Python 3.12 or later with boto3 and authenticated AWS access. For example,
from the repository root, with `BENCH_PRIVATE` set to a new absolute directory
outside the repository and `BENCH_OUTPUT` to a new public results directory:

```sh
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" --config "$BENCH_PRIVATE/config.json" check-config

uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" --config "$BENCH_PRIVATE/config.json" provision

uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" start

uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" --wait status

uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" --output "$BENCH_OUTPUT" collect

uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/runner.py \
  --private "$BENCH_PRIVATE" terminate
```

`check-config` makes no AWS calls. Provisioning creates exactly three on-demand
hosts with encrypted 100 GiB gp3 root volumes that delete on termination. The
six-hour default shutdown fallback terminates the instances; change
`shutdown_minutes` within the supported 1–720 minute range when explicitly
needed. Always run `terminate`, including after setup/testing failures. It
checks each instance's run ownership tag before acting and waits for terminated
state. It never deletes your pre-existing network or IAM resources.

The three jobs run independently through SSM. `status` prints suite counts,
nonpassing engine records and service states; `--wait` follows them to completion.
A setup failure leaves private host logs at the run's private root; inspect those
through SSM before termination. Incomplete suites are refused by the public
collector, rather than being presented as complete results. Collect the private
logs separately if needed; do not publish them.

## Resource and measurement profile

Each default host has 8 vCPUs and 32 GiB nominal RAM. All database servers use
CPUs 0–3. Redis Software has a 16 GiB container cap and 4 GiB database memory;
PostgreSQL and ClickHouse each have an 8 GiB container cap. The Linux client has
CPUs 4–7, an 8 GiB cap, four DuckDB threads and GOMAXPROCS=4. Servers are resident,
and query engines run sequentially in fresh client processes. Native DuckDB is
embedded in the client, so its total resource use differs from client/server
products. These are explicit baseline profiles, not equal-cost or optimally
tuned product configurations.

The client shares the Redis Software Linux network namespace. Redis uses TLS;
PostgreSQL uses its local wire protocol and ClickHouse local uncompressed HTTP
Arrow. Query timing excludes setup, connection opening, loading, dialect export
and validation, and includes complete result fetch/Python materialization.
Every query has one warm-up and three timed executions; all four results are
validated as duplicate-preserving multisets. See the
[harness method and dialect rules](../README.md). The saved original and
translated SQL and hashes make adaptations reviewable.

A successful collection produces per-suite metadata, query records, original
and translated SQL, query/source hashes, actual package/image versions, worker
CPU/memory observations and postflight QPF evidence. It checks the complete
base64 archive's length/SHA-256 over SSM before extracting it. It also generates
`RESULTS.md` and `summary.json` with [the report generator](../comparison_report.py).
Review the public output for private material before committing it to GitHub.

Bootstrap bundles are uploaded in bounded SSM chunks. The controller verifies
the complete encoded length and SHA-256 before extraction; a corrupt upload
cannot start the benchmark. This also supports harness bundles larger than a
single SSM command's payload limit.

## Canonical dependency and fresh-host comparisons

The canonical rerun source is `dd3fbd250505535aef617e840359c76d06d51542`,
requiring `github.com/redis/go-redis/v9 v9.24.2-0.20261208160805-fb01e370b508`
with no replacement. Use the lifecycle commands above with a fresh private state
directory and a new results directory. Preserve the historical candidate's
actual source and fork dependency.

On each owned Linux host, collect a sanitized compiled dependency receipt with
[dependency_proof.py](dependency_proof.py). Supply its pinned Go executable,
module/build cache environment and exact source/library paths privately:

```sh
python dependency_proof.py --repo "$BENCH_REPO" --library "$BENCH_LIBRARY" \
  --go "$BENCH_GO" --revision dd3fbd250505535aef617e840359c76d06d51542 \
  --version v9.24.2-0.20261208160805-fb01e370b508 > dependency-proof.json
```

Bind the receipt's binary SHA-256 to the library hash in the collected native
metadata. The receipt rejects source/module/build mismatches, dirty builds and
replacements, and exports no local paths.

Audit a complete standalone pass and compare it with the previous run:

```sh
python benchmarks/olap-release/audit_ec2_results.py "$BENCH_OUTPUT" \
  --output "$STUDY_OUTPUT/evidence-audit.json"
python benchmarks/olap-release/historical_report.py "$PREVIOUS_OUTPUT" "$BENCH_OUTPUT" \
  --output "$STUDY_OUTPUT"
```

The historical report independently audits both complete passes, requires
matching executed SQL and table/result row counts, retains every product/query
timing change, and records environment/profile/source-manifest differences.
It explicitly labels fresh-host confounders and does not assert cross-run typed
result equality or causal speedup. The stricter same-host paired reporter
remains unchanged. Independently regenerated source-container bytes may differ;
consult the saved source manifests rather than assuming identical loaded data.

## Existing preloaded fixtures

To repeat query timing without provisioning or reloading, use the existing
harness inside the same verified Linux client namespace with its private
`connection.json`, `server.json` and source files, and a **new** output directory:

```sh
python benchmarks/olap-release/supervise.py tpcds --scale-factor 0.1 \
  --private "$BENCH_PRIVATE" --output "$BENCH_OUTPUT" --reuse-loaded \
  --include-postgresql --include-clickhouse
```

Substitute `ssb` or `tpch` for the other suites. Reverify active QPF/effective
workers/routing before timing. The fresh-host bootstrap deliberately refuses an
existing source tree; it never silently resets an existing benchmark database.

## Arrow-backed managed scans

For this variant, add `arrow_scan` to the private controller configuration.
Set `module_source` to a local Apache Arrow module source checkout and
`module_revision` to its commit SHA for the result record. To measure
uncommitted driver changes, also set `driver_patch` to a patch against the
pinned driver revision. The runner uploads the optional patch and the module
build inputs over SSM. Each host builds its
own package, installs it before creating the database, and verifies that
Redis Software exposes `ARROW.HMGET`. Set `arrow_scan.backend` to `arrow`
to use the independent direct RESP3 backend throughout the run. The default
`native` backend applies Arrow transport only to the benchmark's SELECTs.

Set `arrow_scan.aggregate_pushdown` to `exact` for a separately labeled
Query Engine pushdown profile. Set `arrow_scan.compute` to `true` to
exercise the module 0.6 opt-in managed integer compute path and record
its page and row counters. The default profile keeps aggregate pushdown
disabled.

For SQL latency runs, set `arrow_scan.profile` to `all-features` or
`fastest`. Both select direct Arrow, exact Query Engine pushdown, module
compute, managed segment joins and CTE fusion, and indexed candidate
pruning. The setup publishes compatible fact projections for TPC-H
`lineitem`, SSB `lineorder`, and the three TPC-DS sales tables. It also
builds the TPC-DS Q76 missing-value indexes before timing. The two profiles use the same SQL and validate full
results, with no concurrent foreground GET workload. Use Arrow module 0.10
with direct HASH reads, predicate-first reads, and join-state reuse enabled.

`all-features` also enables shard cursors and plan handles. `fastest` uses
driver paging and inline plans, which previously had lower suite SQL latency.
Compare the two profiles using the same pinned versions and SF 0.1 source
data. The recorded counters show which optimizations each query actually used.

The default harness profile selects the Arrow statement transport, disables aggregate
pushdown, and buffers query outputs and reads the statement scan counters after fetching the complete
result. It verifies the module path for a query when every warm-up and timed
execution decodes Arrow pages and the results match DuckDB. Collection exports
per-query scan evidence in `arrow-scans.json` and binds it to the module
binary SHA-256 and driver patch SHA-256 in `redis-postflight.json`. Record
module and native runs as distinct transport profiles.

For a same-host comparison, run [arrow_scan_compare.py](../arrow_scan_compare.py)
on the original Linux client profile and loaded SF 0.1 fixture. Pass the
suite, private configuration directory, exported SQL directory, and one or
more `--query` numbers. It alternates native and Arrow execution order with
aggregate pushdown disabled in both. It checks every result against DuckDB
and records request and decode timings for the Arrow reads. Run this after
the full suite to avoid competing for the fixture's CPUs.

## Paired driver comparisons without reloading

After a complete successful baseline pass, collect it before changing the
driver. The example below compares profiles between driver revisions. For #871's
same-binary transport comparison, use the explicit option/labels shown later.
Use [repeat.py](repeat.py) with the same private ownership state:

```sh
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/repeat.py profile \
  --private "$BENCH_PRIVATE" --suite tpch --label baseline

# Wait for the owned profile service to complete before starting the next step.
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/repeat.py rerun \
  --private "$BENCH_PRIVATE" --label changed --revision FULL_PINNED_COMMIT_SHA
```

The controller checks ownership, refuses active fixture jobs, requires all four
engines' complete prior validations and independently verifies Software
4x QPF/TLS/RESP3 before launching work. `rerun` preserves the old host results
and exact harness overlay, switches/builds the pinned driver revision and runs
all four engines with `--reuse-loaded`. Each label must be new. Follow progress
and collect into a distinct local output directory with `runner.py status` and
`runner.py collect`. The same `terminate` command still owns instance cleanup.

Use `runner.py --suite ssb --output ... collect` (or `tpch`/`tpcds`) to collect
one completed host before the others finish. The combined report is generated
once all three suite directories are present. `--suite` does not apply to fleet
provisioning or termination. The repeat controller also accepts `--suite` so
independent hosts can advance separately.

For TPC-H/TPC-DS, a new disposable client reinstalls its pinned DuckDB extension
inside the same container before query preparation. Its original `/tmp` cache
disappears with the old container. This setup step does not regenerate or reload
the source and stays outside query timing.

`profile` runs the opt-in `TestOLAPQueryProfile` over TPC-H Q1 by default on its already
loaded fixture, with four client CPUs/8 GiB and four query workers. It saves Go
CPU/allocation profiles and top reports under a private host profile path. The
temporary profile test is restored on exit. Run it once per revision using
different labels, after each native timing pass. Compare typed result digests
as well as the independently validated native results. Go profiles use Go Arrow
allocation; primary C-bridge benchmark timings use C Arrow allocation. Keep raw
profiles, binaries, generated scripts and operational logs private. Check profile
service completion through SSM; `runner.py status` reports benchmark services.

Finish collection or profiling on a host before starting another export/profile
operation on that same host: these use its shared export archive. Digest checks
reject an archive replaced during transfer; repeat collection after the other
operation finishes. Operations on different suite hosts are independent.

Generate the paired per-query report after both passes are collected:

```sh
python benchmarks/olap-release/paired_report.py "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" \
  --output "$COMPARISON_OUTPUT"
```

The report refuses incomplete validation, changed source/query hashes or changed
saved engine/package/harness profiles. It retains every per-query timing change;
one baseline-first pair does not establish statistical significance.

For #871 transport controls, use the **same changed binary** with the database
option disabled/enabled. `profile` requires `--suite tpch` or `--suite tpcds`;
`--query` selects a numeric SQL corpus ID, and `--repeats` is 1 through 10.
Run Q1/Q9 for TPC-H and Q4/Q76 for TPC-DS, sequentially per host:

```sh
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/repeat.py profile \
  --private "$BENCH_PRIVATE" --suite tpch --query 9 --label q9-legacy \
  --hash-batch-reads false --repeats 3
# Wait for completion, then repeat with a new label and --hash-batch-reads true.
```

Every profile records top-level command types, pipeline dispatch counts, RESP
bytes, Go allocations/GC and typed result digest. A separate authenticated
connection probes PING every 10 ms and reports numeric latency percentiles and
errors. Server cgroup CPU counters bracket the entire repeated profile process.
CPU/allocation sampling, the diagnostics sidecar and the PING probe perturb
these runs; use their attribution and paired controls, not their timings as
primary benchmark numbers. PING includes network/client scheduling and its tail
sample count can be small. Lost ticks are not queued; this is not a latency SLO
load test. Raw execution diagnostics contain SQL/keys and stay private.

Collect a finished profile through the whitelisted collector (one operation per
host at a time):

```sh
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/profile_report.py \
  --private "$BENCH_PRIVATE" --suite tpch --label q9-legacy --output "$PROFILE_OUTPUT" --wait
```

It checks ownership/service success, complete repetitions and consistent typed
result digests. It exports numeric metrics, profile/query/binary hashes, cgroup
counter deltas and symbol-level top reports, rejecting operational identifiers
or private paths. Raw pprof, binaries, logs and literal-bearing diagnostics stay
on the private owned host until cleanup.

Audit two or more complete collected passes without AWS access:

```sh
python benchmarks/olap-release/audit_ec2_results.py \
  "$BASELINE_OUTPUT" "$BATCH_ENABLED_OUTPUT" "$DEFAULT_OUTPUT" \
  --profiles "$PROFILE_OUTPUT" --output "$COMPARISON_OUTPUT/evidence-audit.json"
```

This checks every engine's complete-fetch validation counts, worker exit/OOM
status, CPU affinity, client memory limit, native-library hash and Software
pre/post RAM/4x QPF proof, in addition to paired source/query/harness checks.

`--wait` waits up to nine minutes for the owned profile service, then applies
the same success/repetition checks. Collect before launching the next profile.
With all eight public profile folders collected, generate their comparison:

```sh
python benchmarks/olap-release/ec2/profile_comparison.py "$PROFILE_OUTPUT"
```

Use labels `q1-legacy`/`q1-batch`, `q9-legacy`/`q9-batch`, `q4-legacy`/`q4-batch`
and `q76-legacy`/`q76-batch` on the corresponding suite hosts. This report checks
the same source/query/test/binary identities and exact typed multiset digests
within each pair. It preserves CPU, allocations, bytes, command/pipeline counts
and latency metrics alongside the primary native benchmark reports.

Omit `--profiles` when auditing only native timing passes. The baseline
preflight is the initial live readback embedded in `metadata.server`; repeat
passes additionally retain a fresh `redis-preflight.json`.

For a baseline-versus-changed **source revision** study, collect baseline profiles
before `rerun` switches the source, then collect changed profiles after the native
changed pass. Leave `--hash-batch-reads` unset to retain its disabled default.
Use labels `q1-baseline`/`q1-changed`, `q9-baseline`/`q9-changed`,
`q4-baseline`/`q4-changed` and `q76-baseline`/`q76-changed`, three repeats each.
Keep the exact same profiling test source across revisions.

```sh
python benchmarks/olap-release/ec2/revision_profile_comparison.py "$PROFILE_OUTPUT" \
  --baseline-revision "$BASELINE_SHA" --changed-revision "$CHANGED_SHA"
python benchmarks/olap-release/audit_ec2_results.py \
  "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" --revision-profiles "$PROFILE_OUTPUT" \
  --output "$COMPARISON_OUTPUT/evidence-audit.json"
```

The revision comparator requires full source pins, identical paired methods and
resources, three executions per condition and matching typed multisets for all
six executions of each query. Binary identity must be stable within a revision
and suite. Unlike the #871 option control, the two revisions use different
driver binaries. The combined audit binds profile source/query hashes and row
counts to the native passes. Use `--profiles` only for the historical same-binary
HASH batching control; the two profile audit options are mutually exclusive.

For an intentionally partial intermediate control, explicitly name the complete
suites that actually ran. This keeps omitted suites visible and checks the
control source pin without implying 134-query coverage:

```sh
python benchmarks/olap-release/audit_selected_suites.py \
  "$BASELINE_OUTPUT" "$CONTROL_OUTPUT" --control-revision "$CONTROL_SHA" \
  --suites ssb tpch --output "$CONTROL_AUDIT"
```

The default native audit still requires all three suites. Selected-suite output
records baseline and control execution counts separately, with selected and
omitted suites. It does not fill absent suites with another pass's results.

## Supplemental client-memory controls

Use [memory_control.py](memory_control.py) after both complete native passes and
primary profiles have been collected. It runs TPC-H Q1/Q9 or TPC-DS Q4/Q76 from
two pinned sources without changing the original checkout, six-file runtime
harness or profile test. Each source/query uses three **fresh client processes
and containers**, with CPUs 4–7, four workers and an 8-GiB client cap. One host's
export/profile/rerun/memory operations must remain serial. Separate suite hosts
may run concurrently.

```sh
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/memory_control.py launch \
  --private "$BENCH_PRIVATE" --suite tpch --label memory-final \
  --baseline-revision "$BASELINE_SHA" --changed-revision "$CHANGED_SHA"

uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/memory_control.py collect \
  --private "$BENCH_PRIVATE" --suite tpch --label memory-final \
  --profiles "$PROFILE_OUTPUT" --output "$MEMORY_OUTPUT" --wait

# Repeat launch/collect with --suite tpcds, then audit both collected suites.
python benchmarks/olap-release/ec2/memory_control.py audit \
  --profiles "$PROFILE_OUTPUT" --output "$MEMORY_OUTPUT"
```

Use full source SHAs and a new label. The controller checks ownership, complete
native validations and fresh Software RAM/4x QPF/TLS/RESP3 pre/post proofs.
Collection refuses incomplete records or results differing from primary profile
source/query hashes, row counts or exact typed multisets. The two suites total
**24 supplemental executions**, separate from native and attribution-profile
counts. Raw logs and operational paths remain private.

CPU/allocation profiling, diagnostics, PING and telemetry are disabled. The Go
Arrow test samples HeapAlloc every 10 ms, includes pre/post-fetch endpoints,
captures heap after forced GC, and records process RSS and client-cgroup memory.
Sampled heap peaks are lower bounds and include uncollected garbage. Post-GC
heap includes fetched result strings and open statement/connection state.
Process peak RSS uses Linux `/proc/self/status` `VmHWM`, with current `VmRSS`
from the same before/after snapshots, and covers startup through post-fetch
capture. Normalized `getrusage` maximum RSS is retained separately because the
accounting sources can disagree. Fresh cgroup
current/peak include runtime/native memory and charged page cache. Sampling and
forced GC perturb these controls. They neither replace native query timings
nor turn allocated-byte reductions into a guaranteed peak-memory reduction.

## Experimental raw-streaming dependency comparisons (#888)

The [#888 study](../results/issue888-sf01-ec2-2026-12-07/README.md) keeps three
source/dependency phases distinct. The main primary comparison uses the same
released client base before and after the proposed streaming fix; a third pass
retains the earlier client version to separate upgrade effects:

| Phase | Frozen driver source | Dependency |
|---|---|---|
| Pre-upgrade | `48a639b6b1800caeae59500f57fc1465cc1024cf` | go-redis v9.24.0 |
| Primary control | `1564f8edeed3f424fe06e02ebb08afcb8e0800b0` | go-redis v9.24.1 |
| Experimental changed | `45c90d9653922968ec2638e6293af791e4172a79` | v9.24.1 with the exact temporary contribution replacement recorded in that source |

The frozen changed phase used the then-unmerged contribution in
[go-redis PR #4512](https://github.com/redis/go-redis/pull/4512), with the exact
temporary replacement recorded in its source. These are historical reproduction
pins. Upstream #4512 merged on 2026-12-08; current PR #892 uses the canonical
merge without a replacement. See the [canonical integration record](../../../docs/sdlc/changes/raw-streaming-888/canonical-integration.md)
for fresh test/CI evidence. Do not silently substitute that newer dependency,
an upstream branch tip, or a local patch into the frozen benchmark phases.

Start with a fresh private configuration pinned to the pre-upgrade source and
run the normal provision/start/status/collect sequence. Collect its complete
native output and any profiles into separate directories. Then reuse the loaded
fixtures with `repeat.py rerun` at the dependency-only control pin and collect
again before changing source. Finally repeat at the experimental changed pin.
For example, after each preceding phase is complete and exported:

```sh
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/repeat.py rerun \
  --private "$BENCH_PRIVATE" --label upgrade-control \
  --revision 1564f8edeed3f424fe06e02ebb08afcb8e0800b0

# Wait for status/collection and the control's profiles before switching again.
uv run --with boto3==1.44.19 python benchmarks/olap-release/ec2/repeat.py rerun \
  --private "$BENCH_PRIVATE" --label experimental-changed \
  --revision 45c90d9653922968ec2638e6293af791e4172a79
```

Use new output directories and labels for every phase. Reverify effective
Software RAM/4x QPF/TLS/RESP3 settings, retain the same SQL, fixture and six runtime
harness hashes, and independently validate all four products. Each complete
phase has 2,144 outputs. The primary control/changed pair has 4,288; the separate
pre-upgrade pass adds 2,144. Do not fill missing coverage from another source.

Collect a public-safe dependency proof for every source and built binary:
require/replace module versions and checksums, driver source, native binary
SHA-256, resolved `internal/proto/reader.go` SHA-256, and sanitized dependency
entries from `go version -m`. A caller-supplied manifest by itself does not
prove which dependency a binary contains. Keep paths and operational state
private. Compare and audit the primary pair with the revision-profile and
native audits described above. For the additional pre-upgrade phase, use an
all-phase native audit with the original phase first. Its initial live preflight
is recorded in metadata, while repeat phases have separate preflight receipts.
Do not attach primary profile comparisons to that three-phase invocation: its
first two native phases are the dependency-upgrade pair, not control/changed.

```sh
python benchmarks/olap-release/audit_ec2_results.py \
  "$PRE_UPGRADE_OUTPUT" "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" \
  --output "$STUDY_OUTPUT/evidence-audit.json"

python benchmarks/olap-release/audit_ec2_results.py \
  "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" --revision-profiles "$PROFILE_OUTPUT" \
  --output "$STUDY_OUTPUT/primary-evidence-audit.json"
```

The native auditor requires at least two complete phases; it does not support a
single-phase pre-upgrade invocation. These audits reuse the retained query
outputs and never add to physical execution counts.

### Portable actual-TCP controls

[managed_streaming_report.py](../managed_streaming_report.py) runs an already
built Go test binary and records all timed and separate fresh-process memory
trials. It uses no Redis service: a synthetic RESP3 endpoint and client share
one process over loopback TCP. Run it on the idle EC2 client profile, with no
native query, profiling or correctness activity sharing that suite host.

Create new isolated worktrees for the primary control and changed source. Copy
the same frozen `managed_raw_transport_bench_test.go`,
`managed_raw_streaming_bench_test.go` and
`managed_raw_streaming_memory_test.go` payloads into both worktrees, including
the existing helper test that the new tests extend. Preserve the original source
checkouts and runtime harness. Record those test hashes separately from the
production source pins; changes outside those three test payloads must match
each chosen source/dependency exactly.

Build each binary on Linux ARM64 with its actual module configuration, saving
`go list -m -json github.com/redis/go-redis/v9` to a private module manifest and
sanitized compiled dependency information from `go version -m` independently.
Use the manifest from the same checkout that produced the binary. The portable
runner whitelists public module/version/checksum fields and discards local
module paths. For one source, after the Linux build:

```sh
python benchmarks/olap-release/managed_streaming_report.py \
  --binary "$TCP_BINARY" --test-source-root "$TCP_SOURCE/go" \
  --module-manifest "$TCP_MODULE_MANIFEST" --source-sha "$TCP_SOURCE_SHA" \
  --goredis-version v9.24.1 --method-label "$TCP_METHOD_LABEL" \
  --repeats 3 --benchtime 300ms \
  --private-logs "$TCP_PRIVATE_LOGS" --output "$TCP_OUTPUT"

python benchmarks/olap-release/managed_streaming_report.py \
  --output "$TCP_OUTPUT" --audit
```

The EC2 execution isolates the runner and its children in a fresh client
container with CPUs 4–7, GOMAXPROCS=4, an 8-GiB memory/swap cap and no external
network; loopback remains available for the synthetic endpoint. The host paths
above must be mounted at matching paths inside that container. Repeat with the
other source and a new output/private-log directory. Each source has six cases
and two transport modes, with three timed trials and three fresh memory
processes per condition: **36 timed and 36 memory trials per source**, or 72 of
each across the pair. Record the runner hash, binary/test hashes and actual CPU/
memory isolation proof alongside its sanitized output. Never publish raw logs.

Cases cover narrow/wide-value 10,000-row pages, wide-column pages, oversized
aggregate frames, a single 20-MiB bulk and four cursor pages. Both modes fully
validate binary row/key/value contents. Timed controls include that validation;
the separate memory method samples Go heap every 1 ms plus endpoints. CPU covers
both endpoints and validation. Post-GC heap retains the peer frame, first/last
pages, connection and permitted reusable cursor buffer. Sampled peaks are lower
bounds including garbage; lifetime RSS includes fixture construction/warm-up.
The raw mode's zero reusable-buffer capacity is not zero temporary raw-frame
memory; those allocations still contribute to heap/RSS. Inspect every trial,
including large-body latency, capacity, memory and CPU regressions, before
choosing the candidate. These controls do not replace native benchmark timing
or imply universal speedup or peak-memory reduction.

After both source outputs and the public-safe `environment.json` and compiled
binary proofs have been collected beneath `control/` and `candidate/`, generate
and independently audit the paired report with
[managed_streaming_compare.py](../managed_streaming_compare.py):

```sh
python benchmarks/olap-release/managed_streaming_compare.py "$TCP_PAIR_OUTPUT" \
  --control-revision "$CONTROL_SHA" --candidate-revision "$CHANGED_SHA"

python benchmarks/olap-release/managed_streaming_compare.py "$TCP_PAIR_OUTPUT" \
  --control-revision "$CONTROL_SHA" --candidate-revision "$CHANGED_SHA" --audit
```

This checks all 144 retained trials, exact test/resource/module identities and
compiled dependency proofs. It separates unprofiled benchmark timings from the
instrumented CPU/memory controls, records all three values for every metric,
and preserves increases. In the #888 study, lower unprofiled timing did not
prevent higher instrumented oversized-bulk elapsed/system CPU or higher
wide-value retained/sampled heap. Do not collapse these distinct metrics into
an all-latency or all-memory improvement claim.

## Managed aggregate inputs (#898)

The [2026-12-08 study](../results/issue898-sf01-ec2-2026-12-08/README.md) includes a [replay runbook](../results/issue898-sf01-ec2-2026-12-08/RUNBOOK.md). After full suite passes on idle owned fixtures, `native_query_control.py` runs a balanced ABBAABBA native selected-query control, preserving standard worker result records and pre/post QPF receipts. `audit_native_query_control.py STUDY` checks raw record digests, native library identity, resources, successful exits, complete validations and calculated medians. This supplements full four-product coverage.

## Exact decimal scratch (#899)

The [#899 study and replay instructions](../results/issue899-sf01-ec2-2026-12-08/RUNBOOK.md) preserve fresh paired and historical comparisons. `native_query_control.py --label LABEL --query QUERY` supports distinct balanced selected-query controls on an idle owned host. Export each control separately and audit with `audit_native_query_control.py STUDY --control LABEL`; labels cannot escape the fixture/study folder. All controls supplement complete four-product SF 0.1 validation.

## Merged #677/#679/#899 rerun

The [merged-main SF 0.1 study](../results/merged-main-sf01-ec2-2026-12-08/README.md) uses fresh RAM indexes and [replay instructions](../results/merged-main-sf01-ec2-2026-12-08/RUNBOOK.md). `index_mirror_proof.py --root PRIVATE_ROOT`, run postflight in the owned Software network namespace, verifies actual FT.INFO integer-key TAG mirror fields/types and exports counts/schema without physical index names. This observer does not alter indexes or query execution.

## Main including #906 rerun

The [main including #906 SF 0.1 study](../results/main906-sf01-ec2-2026-12-08/README.md) uses fresh RAM indexes and [replay instructions](../results/main906-sf01-ec2-2026-12-08/RUNBOOK.md). `index_mirror_proof.py --root PRIVATE_ROOT`, run postflight in the owned Software network namespace, verifies actual FT.INFO integer-key TAG mirror fields/types and exports counts/schema without physical index names. This observer does not alter indexes or query execution.

## Projection coverage for conditional and brand aggregates

The managed TPCH part projection includes `p_type` for conditional promotion
revenue. Its bounded low-cardinality dictionary is retained; `p_name:text`
continues to handle wider high-cardinality names. Executing the original Q14
conditional decimal SUM in the module also requires the driver's conditional
join capability; projecting the column alone does not add expression support.

The TPCDS item projection includes `i_brand_id`, `i_brand:text` and
`i_manufact_id`, which Q3/Q55 reference beyond the earlier category/manager
projection. These are configuration changes to newly ingested benchmark
fixtures, not automatic projection publication for arbitrary application SQL.
Keep source data and SQL unchanged. Compare original and corrected profiles
with the same driver/module first, and use the same corrected profile for
subsequent baseline/candidate execution comparisons. Loading is untimed.

# Validation and review

Dated 2026-12-07 America/Los_Angeles (2026-12-08 UTC).
The original experiment, benchmarks, independent data review, publication checks
and cleanup are complete. Upstream #4512 merged on 2026-12-08. PR #892 now uses
the exact canonical merge with no replacement; fresh integration tests/CI are
recorded in [canonical integration](canonical-integration.md). Historical results
below remain attributed to their original source/dependency identities. Human
review remains outstanding. See [intent](intent.md), [spec](spec.md), [plan](plan.md)
and the [study](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/README.md).

## Frozen source and dependency scope

- Pre-upgrade main: `48a639b6b1800caeae59500f57fc1465cc1024cf`, released go-redis v9.24.0.
- Primary dependency-only control: `1564f8edeed3f424fe06e02ebb08afcb8e0800b0`, released v9.24.1.
- Experimental candidate: `45c90d9653922968ec2638e6293af791e4172a79`, canonical v9.24.1
  require with temporary replacement `github.com/alberttwong/go-redis/v9
  v9.0.0-20261208021352-9705f6c02587`.

The replacement module checksum is
`h1:PYUIreTIDqengfb7UCt2iwuog28jU/83Bla8L6UCk4g=`. Its exact upstream contribution
commit is `9705f6c02587c7ea2ef69e0bafc6b5f10dfbe2aa`, based on released v9.24.1
`c05142b97cd6a9b06b634149820e8e14837f619d`. Independent comparison of all non-test
Go dependency files found only `internal/proto/reader.go` changed; its SHA-256 is
`32030f04affbbcf63567eaa2d29d4316d708ff3a8182e94a097af06c9eed9579`.

The dependency's public API, hooks and NoRetry remain unchanged. Driver production
Go decoder/SQL/row-layout code and the 16-MiB frame-retention policy are unchanged.
The original, upgrade-only and patched sources must not be relabeled as one
another. Primary A/B measurements compare the v9.24.1 control with the fix;
compiled binary/module/replacement proof is required alongside source pins.

## Completed checks

- Frozen-source full Linux Software suite: **1,816 top-level passes, 467
  capability/explicit opt-in skips, zero failures**, across all packages.
  The [receipt](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/software-validation.json)
  records candidate `45c90d9653922968ec2638e6293af791e4172a79`, a separate
  three-shard Software RAM fixture, active verified 4x QPF, six Search workers,
  `mnp`, 32 connections, noeviction and verified TLS/RESP3 before and after tests.
  It started after all SSB native timing/export work completed. No assertions
  were weakened or skips broadened; the full test log remains private.

- Full pure Go suite: all packages passed; root package **64.023 seconds**.
- Focused driver race checks: passed, **2.270 seconds**. Independent ownership,
  no-replay, recovered-ID, partial-outcome and attribute race checks also passed,
  **2.276 seconds**.
- `go vet ./...`, native shared-library build and generated-function inventory:
  passed.
- Focused local Redis Software checks: **9 top-level passes, zero skips and
  zero failures**, root **83.722 seconds**. Setup used `make -C go redis-up` on
  a dedicated three-shard RAM fixture with active effective 4x QPF verified
  before the tests. No other live suite shared that fixture.
- Final Python support suite: **187 tests, 184 passed and 3 optional skips**,
  **23.156 seconds**. Seven portable TCP runner tests, seven paired-comparator
  tests and nine memory-payload/collector tests passed independently. The saved
  paired TCP comparison audit validates all **144 retained trials**.
- Upstream full `internal/proto` suite: passed, **0.346 seconds**. Focused
  raw-bulk race checks passed, **1.661 seconds**; proto vet/gofmt/diff checks passed.
- The focused allocation regression reproduces on released v9.24.1 and current
  official master `3368b303`: **1,000 allocations for 1,000 values**. The patched
  reader eliminates the per-value allocation in that isolated test.

Strict tests cover exact binary/NUL values, attributes, duplicate fields,
scalar/large bodies, next-frame boundaries, truncated transport, declared-length
limits, writer failures and short writes. Existing managed-cursor tests retain
no replay, recovered-ID cleanup, partial-outcome rejection, row ownership and
retained-capacity checks. New actual-TCP controls validate every row/key/value;
reported zero raw-mode reusable-buffer capacity does not imply zero frame memory.

Independent upstream and driver correctness/lifecycle review found no actionable
production issues. A preliminary memory-control claim checked only edge values;
it was corrected to validate every row/key/value before the test payload was
frozen. Preliminary local smoke artifacts remain private and are not EC2
performance evidence. The [released-API controls](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/released-api-controls/README.md)
retain the exploratory Mac comparison and the whole-frame API's higher byte
allocation. The [upstream record](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/upstream/README.md)
saves the production patch, exact source/file/module hashes and license.
[Upstream CI](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/upstream/ci.json)
completed **37 successful checks and one skip**, at contribution commit
`9705f6c02587` in the recorded 2026-12-08 UTC snapshot. Upstream #4512 is ready
for human review at that snapshot. The later upstream merge and canonical
integration are recorded separately; the snapshot remains unchanged.

## EC2 native validation completed

Three fresh EC2 hosts completed all SSB 13, TPC-H 22 and TPC-DS 99 SF 0.1 queries on
Redis Software RAM/verified active 4x QPF, DuckDB, PostgreSQL ADBC and ClickHouse
Arrow. One warm-up plus three timed complete outputs per query/engine yields
**2,144 validated outputs per phase, 6,432 for all three phases, and 4,288 for
the primary pair**. Every output passed. The pre-upgrade, dependency-only control
and temporary replacement candidate remain separately identified.

Preserve unchanged loaded data, SQL, six-file runtime harness, tolerance,
transport and resource caps. Independently compare complete duplicate/NULL
preserving multisets with relative tolerance 1e-7 and absolute 1e-6; ordering and
exact Arrow physical types are outside native validation. Require fresh effective
RAM/QPF/TLS/RESP3 proofs and actual compiled replacement identity.

All **24 primary Q1/Q9/Q4/Q76 profile executions** and **12 pre-upgrade profiles**
passed the [primary audit](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/primary-evidence-audit.json)
and [pre-upgrade audit](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/pre-upgrade-profiles/audit.json).
The [24 fresh OLAP memory controls](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/memory-controls/audit.json)
also passed with exact matching primary typed results. Allocation-byte medians decrease 5.92%,
0.05%, 1.05% and 4.18% for Q1/Q9/Q4/Q76, respectively, with unchanged command
counts. Instrumented Go elapsed is lower only for Q1 and slightly higher for the
other three; these results are not native query speedups. Profilers/PING/
diagnostics and sampled memory controls are not native timing.

Native Redis sums changed **4.087892 to 4.104272 seconds** (SSB, +0.40%),
**28.557505 to 28.665332** (TPC-H, +0.38%), and **91.231864 to 91.162339**
(TPC-DS, -0.08%). They are essentially flat, with no demonstrated SQL latency
gain. Repeated Q1 Go profile allocation fell about 5.92%; neither that allocation
result nor lower TCP timing establishes lower native query latency. Ordered
phases with three timed samples and variation in other products do not establish
statistical significance or universal improvements. The
[profile report](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/profiles/REVISION_COMPARISON.md)
retains server/client CPU and all PING/tail-probe increases. The
[memory report](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/memory-controls/RESULTS.md)
shows mixed peaks: Q1 sampled heap 90.903 to 103.320 MiB and RSS 169.734 to
183.379 MiB, Q4 RSS 520.254 to 540.707 MiB, while Q9/Q76 peaks decrease.
Post-GC heap remains broadly similar around 4 MiB; no universal memory win is
claimed.

Linux synthetic TCP controls passed **72 timed trials and 72 fresh memory
processes**, covering two sources, six cases, two modes and three repetitions.
They ran alone on the idle SSB host, separate from native timing and the later
full Software suite. The [saved control](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/tcp-controls/control/RESULTS.md)
and [candidate](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/tcp-controls/candidate/RESULTS.md)
reports and [paired comparison](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/tcp-controls/COMPARISON.md)
retain all trials. All six streaming unprofiled benchmark timing/byte medians
improved in this ordered synthetic pair, including the 20-MiB single-bulk case. **Wide-value
memory regressed:** retained reusable buffer 5 to 8 MiB (+60%), post-GC heap
+16.1%, sampled heap peak +6.9%. Both conditions released oversized frames and
kept retained capacity within 16 MiB. These mixed results do not establish a
universal memory or native-query improvement.

**The separate instrumented oversized-bulk control regressed** despite the lower
unprofiled benchmark median: elapsed **9.271 to 13.390 ms (+44.43%)**, process
system CPU **0.007457 to 0.012815 seconds (+71.85%)**. Sampling and forced GC
perturb that separate control, and both TCP endpoints/full validation share CPU.
The report preserves the increases; no all-metrics latency/CPU win is claimed.
Both TCP endpoints plus full validation share one process; heap peaks are sampled
1-ms lower bounds, retained heap includes peer frame/first-last rows/connection,
and lifetime RSS includes construction/warm-up. The separate OLAP memory method
uses 10-ms sampling and Linux same-snapshot VmRSS/VmHWM; cgroup peaks include
runtime/native allocations and charged page cache. Every trial and regression
must remain visible.

The [all-phase native audit](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/evidence-audit.json)
passed 6,432 outputs, and the [compiled dependency audit](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/dependency-audit.json)
passed all nine phase/suite native libraries. Audit/report reuse does not add
physical trials: total physical executions are 6,432 native, 36 profiles, 24
OLAP memory controls and 144 actual-TCP trials. All comparison paths now identify
pre-upgrade `48a639b6`, primary baseline `1564f8ed` and candidate `45c90d96`
without relabeling their dependency versions.

Independent final data reviews passed with no actionable findings. The
[publication receipt](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/publication-audit.json)
confirms exact deployment-secret/identifier exclusion, strict JSON, local links
and production Go source equality with measured candidate `45c90d96`.

The [cleanup receipt](../../../../benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/cleanup.json)
confirms all three owned instances terminated, zero owned root volumes,
temporary security group deletion and local fixture/network removal. Raw logs
and profiles are retained privately. The estimated compute upper bound is
**$0.9640** at **$0.3264 per instance-hour**; storage, IPv4/network, transfer,
credits and billing adjustments are excluded.

Credentials, commercial licenses, internal policy/owner records and infrastructure
identifiers stay private. The upstream merge and replacement removal are complete; fresh integration
validation is recorded separately. Human driver review remains outstanding;
no driver merge or approval is authorized by this record.

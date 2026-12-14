# Experimental raw streaming allocation fix (#888): SF 0.1 on EC2

Started 2026-12-07 America/Los_Angeles (2026-12-08 UTC).
Status: experimental implementation, all benchmarks/validation, independent
data review, publication checks and cleanup are complete. Human maintainer
review, upstream acceptance and removal of the temporary replacement remain
outstanding; driver #892 stays draft.

Driver [PR #892](https://github.com/redis/redis-adbc-driver/pull/892) addresses
[#888](https://github.com/redis/redis-adbc-driver/issues/888) through the upstream
reader change in [go-redis PR #4512](https://github.com/redis/go-redis/pull/4512).
**This is an experimental upstream-PR candidate, not a released dependency. The
driver PR must remain draft until upstream accepts the change and the temporary
replacement is removed in favor of an accepted canonical dependency.** No merge
or human approval is inferred from the tests or this report. Upstream #4512 is
ready for human review, with [37 checks passed and one skipped](upstream/ci.json)
at contribution commit `9705f6c02587` in the recorded CI snapshot. It is not
merged; driver #892 remains draft.

## What changes

The existing go-redis streaming reader allocates an `io.LimitedReader` through
`io.CopyN` for each bulk body. The proposed upstream change copies through the
reader's existing bounded `bufio.Reader` windows. The writer owns retained frame
bytes under the ordinary `io.Writer` contract; no final values borrow the input
window. It preserves exact frame boundaries and propagates read/write errors
and short writes. It changes neither the public streaming API nor the driver's
decoder, SQL, row layout, HASH batching, group storage or 16-MiB cursor buffer
retention policy. `RawWriteToCmd.NoRetry`, command hooks, same-node routing and
existing cursor/cancellation cleanup remain in use.

The per-value allocation regression was reproduced against both released
v9.24.1 and then-current official master `3368b303`. The released whole-frame
`RawCmd` alternative was tested rather than assuming the preceding study still
applied: ordinary narrow/wide pages still allocated roughly twice the streaming
bytes in the local transport comparison. The
[released-API controls](released-api-controls/README.md) retain all local trials and the rejected byte/object tradeoff. These exploratory Apple M4 results
are not EC2 native-query timing claims.

## Three frozen phases

| Phase | Driver source | go-redis dependency | Purpose |
|---|---|---|---|
| Pre-upgrade | `48a639b6b1800caeae59500f57fc1465cc1024cf` | Released v9.24.0 | Main after merged #887/#890 |
| Primary control | `1564f8edeed3f424fe06e02ebb08afcb8e0800b0` | Released v9.24.1 | Isolate the dependency upgrade |
| Experimental changed | `45c90d9653922968ec2638e6293af791e4172a79` | v9.24.1 with exact temporary contribution replacement below | Isolate the streaming fix against the same released base |

The temporary replacement is
`github.com/alberttwong/go-redis/v9 v9.0.0-20261208021352-9705f6c02587`, module sum
`h1:PYUIreTIDqengfb7UCt2iwuog28jU/83Bla8L6UCk4g=`. Its upstream contribution
commit is `9705f6c02587c7ea2ef69e0bafc6b5f10dfbe2aa`, based on official released
v9.24.1 commit `c05142b97cd6a9b06b634149820e8e14837f619d`. Among non-test Go
dependency files, only `internal/proto/reader.go` differs; its SHA-256 is
`32030f04affbbcf63567eaa2d29d4316d708ff3a8182e94a097af06c9eed9579`.

Canonical module lookup rejects the unmerged PR-only commit through both the
public Go proxy and direct resolution, including its pull-request ref. The
replacement therefore exists only to make this review candidate measurable.
Reports must retain the actual replacement, compiled dependency identity and
source/checksum proof rather than label it simply released v9.24.1. A permanent
fork or vendored dependency is outside scope. The [saved upstream patch and
provenance](upstream/README.md) include the exact production patch, hashes and
[license](licenses/go-redis-LICENSE.txt).

The primary A/B is **v9.24.1-only control versus the experimental fix**. The
pre-upgrade v9.24.0 pass stays separate. Do not attribute a combined dependency
upgrade and fix difference solely to the allocation patch.

## Native benchmark results

All **134 queries passed on all four products in all three phases**, each with
one warm-up and three timed complete fetches. This is **6,432 independently
validated native outputs**: **4,288** in the primary control/changed pair and
**2,144** in the separately retained pre-upgrade phase. No SF 1 or SF 10 suites
are included.

The experimental candidate product totals are below. Values are sums of
per-query medians in seconds, including complete result consumption, not suite
wall times or official TPC scores.

| Benchmark | Queries per engine | DuckDB | Experimental Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0745 | 4.1043 | 0.2740 | 0.2488 |
| TPC-H, SF 0.1 | 22/22 | 0.2145 | 28.6653 | 1.1814 | 0.6048 |
| TPC-DS, SF 0.1 | 99/99 | 1.0890 | 91.1623 | 35.2200 | 4.1056 |

Redis totals by source isolate the released client upgrade from the patch:

| Benchmark | Pre-upgrade v9.24.0 | Primary control v9.24.1 | Experimental candidate | Candidate time change vs control |
|---|---:|---:|---:|---:|
| SSB | 4.107589 | 4.087892 | 4.104272 | +0.40% |
| TPC-H | 28.774841 | 28.557505 | 28.665332 | +0.38% |
| TPC-DS | 91.050409 | 91.231864 | 91.162339 | -0.08% |

**Native complete-query performance is essentially flat; no SQL latency gain
is demonstrated.** SSB and TPC-H sums are slightly higher; TPC-DS is slightly
lower. The phases ran in a fixed order with three timed samples per query.
Other products also varied, so these small differences establish neither
statistical significance nor a causal performance regression or improvement.
Every query increase remains in the [primary per-query comparison](COMPARISON.md).
See [all candidate product/query timings](changed/RESULTS.md),
[control timings](baseline/RESULTS.md), [pre-upgrade timings](pre-upgrade/RESULTS.md)
and the separate [upgrade-only comparison](upgrade-effect/COMPARISON.md). The
upgrade-effect report reuses existing passes; it adds no physical executions.

Repeated Q1 Go profiles allocate **1,568,652,984 to 1,475,762,896 bytes** per
execution, about **5.92% fewer**, while the native suite timings remain flat.
Allocation traffic and instrumented Go elapsed values are separate from primary
native C Arrow complete-fetch timing. Lower synthetic TCP time likewise does
not establish a SQL speedup or universal memory improvement.

## EC2 method and validation

Three fresh EC2 m7g.2xlarge Linux ARM64 hosts, 8 vCPUs/32 GiB, run one suite each.
Each phase reuses its host's loaded source fixture and frozen SQL/runtime harness.
Redis Software 8.8 uses **RAM mode**, one active benchmark primary shard and
verified active **4x QPF**, six Search workers, `mnp`, 32 connections,
`noeviction`, managed snapshot tables, TLS and RESP3. Flex is disabled. Effective
Software settings must be read back before and after every native phase.

Servers use CPUs 0–3; clients use CPUs 4–7, four query workers/threads and an
8-GiB memory cap. Redis has a 16-GiB container and 4-GiB RAM database; PostgreSQL
and ClickHouse each have an 8-GiB server cap. Other server containers remain
resident while engines run sequentially. Embedded DuckDB and client/server
products have different transport/resource profiles; this is not an equal-cost
comparison. The Linux Redis client uses the server container's network namespace.

Each output is independently compared as a disk-backed multiset with duplicate
and NULL preservation, relative numeric tolerance 1e-7 and absolute 1e-6.
Native validation does not assert ordering or exact Arrow physical types.
Original/executed SQL, query/source manifests, actual packages/libraries/images,
worker return/OOM status, affinity/memory caps and all six runtime harness hashes
are retained. The existing scoped TPC-DS Q78 reference correction remains
recorded; this experiment does not change queries or tolerance.

All Q1/Q9/Q4/Q76 primary profile pairs have been exported, with three executions
per source: **24 primary attribution executions**, plus **12 separately labeled
pre-upgrade executions**. The [primary native/profile audit](primary-evidence-audit.json)
binds all exact typed result multisets, row counts and source/query pins. The
[pre-upgrade profile audit](pre-upgrade-profiles/audit.json) checks its 12
additional executions against the control and native query results without
counting reused controls as new executions. The complete
[revision profile report](profiles/REVISION_COMPARISON.md) retains allocation,
CPU, elapsed and PING metrics; primary allocation medians are:

| Query | Allocated bytes, control / candidate | Byte reduction | Objects, control / candidate | Commands per execution, both sources |
|---|---:|---:|---:|---:|
| TPC-H Q1 | 1,568,652,984 / 1,475,762,896 | 5.92% | 40,194,989 / 35,460,048 | 591,973 |
| TPC-H Q9 | 2,531,805,184 / 2,530,538,816 | 0.05% | 35,978,893 / 35,852,563 | 858,181 |
| TPC-DS Q4 | 3,983,605,024 / 3,941,583,800 | 1.05% | 61,465,427 / 60,410,981 | 757,548 |
| TPC-DS Q76 | 1,310,158,936 / 1,255,437,136 | 4.18% | 22,128,585 / 20,081,196 | 730,167 |

Instrumented Go elapsed time is lower for Q1 but slightly higher for Q9/Q4/Q76.
That mixed result is separate from the essentially flat native suite timings.
Profilers, diagnostics and the separate PING probe perturb those runs,
so their elapsed values are not native C Arrow timings. PING includes network,
client scheduling/GC, finite samples and dropped ticks, not server-only latency
or a controlled-load tail-latency SLO test.

The separate [OLAP memory audit](memory-controls/audit.json) passed **24 fresh
processes**, with all exact typed results matched to the profiles. The
[memory report](memory-controls/RESULTS.md) retains every trial. Medians below
are MiB, control / candidate:

| Query | Sampled Go heap peak | Post-GC heap | Process RSS peak | Fresh client-cgroup peak |
|---|---:|---:|---:|---:|
| TPC-H Q1 | 90.903 / 103.320 | 4.250 / 4.257 | 169.734 / 183.379 | 104.152 / 117.586 |
| TPC-H Q9 | 653.083 / 639.796 | 3.987 / 3.977 | 769.527 / 754.246 | 704.207 / 689.340 |
| TPC-DS Q4 | 410.600 / 414.766 | 4.030 / 4.002 | 520.254 / 540.707 | 455.527 / 475.426 |
| TPC-DS Q76 | 136.287 / 133.112 | 3.955 / 3.955 | 220.078 / 215.664 | 154.176 / 149.672 |

**OLAP memory is mixed:** Q1's sampled heap/RSS peaks increase, as do Q4's RSS
and cgroup peaks; Q9/Q76 peaks decrease. Post-GC heap remains broadly similar,
about 4 MiB. Lower allocated-byte traffic does not imply lower peak memory.
The 10-ms HeapAlloc sample peak is a lower bound including garbage; post-GC heap
includes fetched strings and open handles. Linux process-status RSS peaks cover
startup through post-fetch capture. Fresh client-cgroup peaks include runtime/
native memory and charged page cache. Sampling and forced GC perturb these
separate Go Arrow controls; their timing is not native C Arrow timing.

The [full Software receipt](software-validation.json) records the frozen candidate
`45c90d96` passing **1,816 top-level tests**, with **467 capability/explicit opt-in
skips and zero failures**, across all packages. It used a separate three-shard
RAM fixture after all SSB native timing/export work completed, with effective
active 4x QPF, six workers, `mnp`, 32 connections, `noeviction`, TLS/RESP3 verified
before tests and in postflight. No assertions were weakened or skips broadened.
The complete log is retained privately.

## Actual TCP controls

The [portable runner](../../managed_streaming_report.py) runs six synthetic RESP3
cases: narrow and wide-value 10,000-row pages, wide-column pages, oversized
aggregate frames, a single 20-MiB bulk value, and four cursor pages. Both `RawCmd`
and the retained streaming path fully validate every row/key/binary value. The
two primary dependency conditions use the identical three frozen Go test files
and record source, binary and test hashes plus actual module/replacement identity.
Compiled dependency build information must independently match that manifest.

At three repetitions, two sources require **72 timed transport trials and 72
fresh-process memory trials**. These are required controls, not native Redis
query outputs. The Linux client container uses CPUs 4–7, GOMAXPROCS=4, an 8-GiB
cap and loopback-only networking; no other query or correctness suite shares that
host during the controls. All **72 timed and 72 fresh-memory trials passed** full binary row validation.
The [control report](tcp-controls/control/RESULTS.md),
[candidate report](tcp-controls/candidate/RESULTS.md),
[paired comparison](tcp-controls/COMPARISON.md) and
[environment/test-overlay proof](tcp-controls/environment.json) retain every
condition and trial. The paired audit validates all **144 retained trials**,
including unchanged whole-frame controls and both compiled dependency proofs. The six streaming-case medians were:

| Streaming case | Unprofiled benchmark ms, control / candidate | Allocated MiB, control / candidate | Objects, control / candidate | Retained reusable buffer MiB, control / candidate |
|---|---:|---:|---:|---:|
| narrow-page | 14.961 / 12.768 | 6.020 / 4.339 | 160,027 / 90,025 | 2.500 / 2.000 |
| wide-values-page | 16.719 / 14.168 | 9.283 / 7.822 | 160,027 / 90,025 | 5.000 / 8.000 |
| wide-columns-page | 62.880 / 50.315 | 27.653 / 18.767 | 700,030 / 370,028 | 10.000 / 8.000 |
| oversized-frame | 78.397 / 61.770 | 119.521 / 95.969 | 700,046 / 370,046 | 0.000 / 0.000 |
| oversized-bulk | 10.968 / 9.478 | 99.999 / 83.970 | 54 / 44 | 0.000 / 0.000 |
| four-cursor-pages | 250.086 / 198.818 | 104.613 / 72.401 | 2,800,116 / 1,480,109 | 10.000 / 8.000 |

All six streaming unprofiled benchmark timing and allocated-byte medians were
lower in this ordered synthetic comparison. The single 20-MiB bulk was 13.6% lower in time and 16.0%
lower in allocated bytes; the oversized aggregate frame was 21.2% lower in time
and 19.7% lower in bytes. Oversized retained buffers were released in both
conditions.

**The wide-value page has a memory regression:** retained reusable capacity rose
**5 to 8 MiB (+60%)**, median post-GC heap increased **16.1%**, and sampled heap
peak increased **6.9%**, despite fewer allocated bytes and objects. Capacity
remains within the existing 16-MiB retention bound. This is a real tradeoff in
the measured buffer-growth pattern; it must not be presented as universal memory
improvement.

**The separate instrumented 20-MiB bulk control also regressed:** median elapsed
time rose **9.271 to 13.390 ms (+44.43%)**, and process system CPU rose
**0.007457 to 0.012815 seconds (+71.85%)**, even though its unprofiled benchmark
median fell 13.59%. These are different control runs. The 1-ms sampling and
forced-GC memory method perturbs execution, and CPU includes both endpoints and
full validation. The increases remain in the paired report; there is no claim
that all latency or CPU metrics improved. Native complete-query results above
remain essentially flat.

CPU covers the fake TCP peer, client and full validation in one process. The
separate memory controls sample HeapAlloc every 1 ms plus endpoints, retain the
peer frame, first/last decoded pages, connection and permitted cursor buffer
after GC, and report lifetime `ru_maxrss` including fixture construction and
warm-up. Peaks are sampled lower bounds and include uncollected garbage. The
reported capacity is specifically the **reusable cursor buffer**: raw mode's
zero means no such reusable buffer, not zero temporary raw-frame memory. Raw
frames still contribute to allocation, heap and RSS metrics. No universal peak
or latency reduction is inferred from these controls.

## Evidence receipts

| Record | Validated scope |
|---|---|
| [All native phases](evidence-audit.json) | 6,432 complete independently validated outputs |
| [Primary native/profile pair](primary-evidence-audit.json) | 4,288 native outputs and 24 exact typed-matching profile executions |
| [Pre-upgrade profiles](pre-upgrade-profiles/audit.json) | 12 additional profile executions; 36 physical profiles overall |
| [Compiled dependency audit](dependency-audit.json) | All nine phase/suite native libraries, including the explicit temporary replacement |
| [OLAP memory audit](memory-controls/audit.json) | 24 fresh processes with exact primary typed results |
| [Paired actual TCP comparison](tcp-controls/COMPARISON.md) | 72 timed trials plus 72 separate fresh-memory trials |
| [Full Software verification](software-validation.json) | 1,816 top-level passes, 467 explicit skips, zero failures |
| [Publication audit](publication-audit.json) | Exact private-value/identifier exclusion, strict JSON, local links and production-source freeze |
| [Cleanup receipt](cleanup.json) | Three owned instances terminated, no owned root volumes remaining, temporary security group removed |

## Reproduce

Use the [saved EC2 guide](../../ec2/README.md) and its experimental streaming
section. Reverify current company creation-tag policy before provisioning;
keep ownership/configuration state outside Git. Collect and verify each phase
before switching sources. Same-host native/export/profile/TCP/memory operations
remain serial; different suite hosts may run concurrently. Restore the same
loaded fixture for repeat queries rather than measuring reloading.

After collecting the three sources into `pre-upgrade`, `baseline` and `changed`,
run the saved reports with the original pre-upgrade phase first in the all-phase
audit. Its initial live preflight is in metadata; later phases have separate
preflight receipts. The profile flag belongs only to the primary pair:

```sh
python benchmarks/olap-release/paired_report.py "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" \
  --output "$STUDY_OUTPUT"
python benchmarks/olap-release/paired_report.py "$PRE_UPGRADE_OUTPUT" "$BASELINE_OUTPUT" \
  --output "$STUDY_OUTPUT/upgrade-effect"
python benchmarks/olap-release/ec2/revision_profile_comparison.py "$PROFILE_OUTPUT" \
  --baseline-revision 1564f8edeed3f424fe06e02ebb08afcb8e0800b0 \
  --changed-revision 45c90d9653922968ec2638e6293af791e4172a79
python benchmarks/olap-release/audit_ec2_results.py \
  "$PRE_UPGRADE_OUTPUT" "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" \
  --output "$STUDY_OUTPUT/evidence-audit.json"
python benchmarks/olap-release/audit_ec2_results.py \
  "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" --revision-profiles "$PROFILE_OUTPUT" \
  --output "$STUDY_OUTPUT/primary-evidence-audit.json"
python benchmarks/olap-release/ec2/memory_control.py audit \
  --output "$MEMORY_OUTPUT" --profiles "$PROFILE_OUTPUT"
```

These comparison/audit steps reuse saved outputs rather than rerunning queries.
The native auditor requires at least two complete phases; do not present a
single-phase invocation as a successful standalone audit. Physical execution
counts stay 6,432 native, 36 profiles, 24 OLAP memory and 144 synthetic TCP trials.

Independent final data reviews passed. The [publication audit](publication-audit.json)
passed exact deployment-secret/identifier exclusion, strict JSON, local links and
production Go source matching against measured candidate `45c90d96`.

The [cleanup receipt](cleanup.json) verifies all three owned instances terminated,
zero owned root volumes remaining, deletion of the temporary security group,
and removal of the local Software fixture/network. Raw native/profile/TCP/memory
logs remain private. Estimated on-demand compute was **$0.9640**, using
**$0.3264 per instance-hour** from the recorded price quote; this upper estimate
excludes storage, IPv4/network, transfer, credits and billing adjustments.
The completed full Software correctness run used a separate three-shard fixture
after all SSB timing/export work finished.

Credentials, commercial licenses, policy/owner records and infrastructure
identifiers remain private. Human maintainer review, upstream acceptance and
removal of the temporary replacement are the remaining prerequisites. The driver
PR stays draft; no merge or approval is inferred from this evidence.

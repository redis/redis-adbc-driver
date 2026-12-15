# Remaining Redis overhead: December 14 follow-up

Completed December 14, 2026 (UTC evidence is dated December 15). This follow-up starts from driver `3538ccb4a54e6349f726308f52379b886e68ebe8` and the prior one-pass Arrow module candidate. The [first report](README.md) remains the record of the original module optimization and its rejected experiments.

Two fresh dedicated m7g.2xlarge hosts use the identical 100,000-row × 105-column deterministic fixture, resource limits, Linux shared namespace, Redis Software RAM with active verified 4x QPF, authenticated RESP3/TLS, and PostgreSQL ADBC binary COPY. PostgreSQL remains local without TLS. Both servers use CPUs 0–3, clients CPUs 4–7. A campaign has one warmup and six alternating measured full exports per engine per host. The primary clock and every-value/type validation are unchanged; [benchmark.py](benchmark.py) is the exact frozen harness used in the previous final campaign.

## Measurements

| Full export median, seconds | Host A | Host B |
|---|---:|---:|
| Prior one-pass module + unchanged driver | 3.0081 | 3.0313 |
| Columnar lookahead driver candidate | 2.5151 | 2.5124 |
| Final numeric/fused-output driver candidate | **2.4374** | **2.4248** |
| PostgreSQL ADBC, fresh baseline | 1.3443 | 1.3589 |
| PostgreSQL ADBC, columnar campaign | 1.3656 | 1.3641 |
| PostgreSQL ADBC, final campaign | **1.3592** | **1.3591** |

The final driver reduces complete Redis elapsed time by **18.97% / 20.01%** against the fresh prior-driver control, narrowing the PostgreSQL ratio to **1.79× / 1.78×**. All three campaigns completed: **84 fully validated exports**, including 72 measured samples and 12 warmups. No failed timed export was retried. Builds, tests and profiles never overlapped timed exports on the same host.

The fixture, generator, worker/harness, module binary/patch, packages, CPU/memory limits and transport are identical across the three phases on each host. Candidates reuse the immutable loaded fixture without reloading. Redis returns the same 100,000 rows, **391 HASH IPC pages, 49 wire batches and 168,685,048 IPC bytes** per export; only consumed columnar pages change from zero to 391. The [comparison audit](results-ec2-profile-2026-12-14/comparison-audit.json) verifies those facts and all primary-clock samples. Per-phase variation and hashes are in the [baseline](results-ec2-profile-2026-12-14/baseline-audit.json), [columnar](results-ec2-profile-2026-12-14/columnar-audit.json) and [final](results-ec2-profile-2026-12-14/typed-audit.json) audits.

## Profile and implementation

The final read-only Go diagnostic performs five complete fetches per driver phase, with the client pinned to CPUs 4–7 and `GOMAXPROCS=4`, after all export campaigns. Preliminary profiles were also collected between phases; the published before/after profiles are the final pinned diagnostics. It runs as a native Go test in Software’s Linux network namespace, outside the Python client’s 4 GiB container cgroup. It records CPU samples, sampled cumulative allocation profiles, and exact `runtime.MemStats` allocation deltas around each execute/fetch/release. It excludes Python worker startup and IPC file output, so its elapsed time is diagnostic, not a matched benchmark result. CPU samples can exceed elapsed wall time because the producer, consumer and GC run concurrently. Cumulative stacks overlap and must not be summed. Allocation bytes are cumulative traffic, not peak heap or RSS.

The baseline allocates about 994 MB and 22.9 million allocations per export. Sampled allocation profiles attribute about 49% of allocated bytes to `materializeArrowHashRows`, which turns module IPC columns into owned per-cell strings/interfaces for lookahead. `appendDecodedArrow`, `decodeHashProjection` and garbage collection account for substantial client CPU.

The first candidate retains IPC records through the existing unbuffered page handoff, removing row materialization while preserving producer/consumer overlap. The consumer still performs snapshot row-ID/tombstone checks, all required metadata decoding and SQL output conversion. Records are released on fetch error/panic, canceled handoff, receive/cancel race and consumption success/error. The worker owns at most one page beyond the current consumer page; wire windows and request/reply budgets are unchanged. Native/row consumers retain their existing fallback.

The second candidate also parses numeric IPC bytes directly into owned scalar values, avoiding temporary numeric strings. Legacy float-form encodings, explicit text encodings and errors retain the existing decoder. Compatible managed wide output reuses fused integer/text bindings after full metadata decode and timezone fitting. Byte-budget output retains its existing path. Generic types and coercion errors keep their original fallback.

## What remains

| Diagnostic median per export | Baseline A / B | Columnar A / B | Final A / B |
|---|---:|---:|---:|
| Cumulative allocated bytes, decimal MB | 993.90 / 993.92 | 627.41 / 627.40 | **545.84 / 545.87** |
| Allocation count, millions | 22.895 / 22.895 | 11.893 / 11.893 | **4.593 / 4.593** |

Allocated bytes fall **45.08%** and allocation count **79.94%**. The final client CPU profile still spends substantial time decoding stored scalars and building typed output. It is not a direct typed pass-through: Redis stores decimal/text bytes in HASHes and the module returns Binary Arrow columns. PostgreSQL's existing binary COPY path starts with native SQL types. The module binary is unchanged in this follow-up.

A separate final C-API fetch with native module counters reports:

| Server module work for 100,000 rows | Host A | Host B |
|---|---:|---:|
| HASH reads | 1.346 s | 1.363 s |
| IPC serialization | 0.080 s | 0.079 s |
| Total module command time | 1.719 s | 1.740 s |

All 100,000 rows use direct reads, with 10.7 million requested fields and no native-command row fallback. The sample HASH is still a 106-field listpack. Total module time also includes preparation and building column buffers; the named read and IPC counters are not an exhaustive breakdown. These server counters exclude client work; they overlap the pipelined client clock and must not be added to it. Likewise `decode_ns` includes waiting for socket data and is not pure client CPU.

The remaining gap calls for reducing native HASH extraction and converting stored scalar bytes into typed batches with fewer copies. A typed module export would need new codec/error/default compatibility proofs; it was not added speculatively. The prior PostgreSQL analysis remains applicable: a cached sequential scan costs about 13.5 ms without serialization, versus roughly 515–521 ms including binary serialization, measured separately from complete network/client export. PostgreSQL EXPLAIN was not rerun in this follow-up.

Full CPU/allocation tables, exact counters, diagnostic source/binary hashes and all five samples are in the six `*-profile.json` files and the per-host verification files under [the result directory](results-ec2-profile-2026-12-14/). Raw profiles are retained privately.

## Verification and replay

The new columnar-prefetch regression must fail on the prior driver with zero consumed columnar pages and pass after the fix while preserving lookahead and exact large integers/NULLs. Checked-allocator race tests exercise canceled/delivered handoff, cancellation racing receive, consumer errors and retained record lifetime. Existing snapshot mutation, cursor EOF/drop, transport shutdown, projection, early-release and typed-output cases are included in the verified Software pass.

Use the [existing preparation and replay method](README.md#replay), starting with the same pinned module base and archived one-pass patch. Build the selected driver patch with the Makefile version linker flag preserved. Keep the fixture unchanged between baseline and candidates. Use `benchmark.py --read-only --library PRIVATE_LIBRARY --result-file UNIQUE_RESULTS.json`; refuse overwriting an existing result. Run profiles and tests after each complete campaign. Keep raw profiles, configurations and infrastructure receipts private; publish only sanitized evidence and hashes.

See the [intent](../../../docs/sdlc/changes/wide-arrow-profile/intent.md), [specification](../../../docs/sdlc/changes/wide-arrow-profile/spec.md) and [plan](../../../docs/sdlc/changes/wide-arrow-profile/plan.md).

## Evidence and limits

The retained [full driver patch](results-ec2-profile-2026-12-14/driver-typed.patch) applies to `3538ccb4a54e6349f726308f52379b886e68ebe8`; the intermediate [columnar patch](results-ec2-profile-2026-12-14/driver-columnar.patch) is retained for attribution. New regression sources are [columnar/typed equality](../../../go/arrow_wide_prefetch_test.go) and [ownership/cancellation](../../../go/scan_prefetch_arrow_test.go). The [read-only profile source](results-ec2-profile-2026-12-14/wide_scan_profile_test.go.txt) is frozen separately. All three phases use module base `d109dfbea6a12ff922a21add87cf27754fa74e1a` plus the [prior one-pass patch](results-ec2-2026-12-14/module-wide-read.patch).

On each host the columnar race suite passed 26 top-level tests; the final race suite passed 35. Two opt-in tests initially skipped because `REDIS_SNAPSHOT_URI` was absent. After all exports/profiles were collected, those NUL/retained-buffer and schema tests ran separately with a newly verified Software/QPF gate on the now-disposable fixture, and both passed without skips. Their FLUSHDB/index cleanup happened after measurement and evidence collection. See [host A verification](results-ec2-profile-2026-12-14/wide-a-verification.json), [host B verification](results-ec2-profile-2026-12-14/wide-b-verification.json), and their supplemental receipts. `go vet ./...` passed on both hosts. Local focused race tests, offline audit tests, Python compilation, shell syntax and whitespace checks also passed.

Final evidence collection detected different Git object-ID abbreviation lengths in local and remote patch index lines. Exact patch bodies/paths, changed-file content hashes and loaded driver hashes were checked; both original and applied patch representations are retained. No sample was rerun for this metadata-only correction. Operational collection retries did not alter the timed fixture.

Results cover this warm, single-client, in-memory managed export on Arm64. They do not establish cold-read, concurrent, WAN, equal-memory/equal-cost or other table-mode performance. Redis TLS and the stated resource budgets remain part of the comparison. No merge, PR or release is implied.

Both dedicated instances and their owned root volumes are removed after collection; the [cleanup/cost receipt](results-ec2-profile-2026-12-14/cleanup.json) records verified teardown and compute cost. Existing network and IAM resources were preserved.

Final checks: all three campaign audits and the cross-phase comparison audit passed; public evidence passed identifier/private-value and local-link scans. Both repositories passed whitespace checks. The verified EC2 compute cost upper bound is **$0.2683**, excluding EBS, network, taxes and billing adjustments.

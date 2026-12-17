# Implementation and validation plan

Date: 2026-12-17 UTC. Status: complete; measurements, validation and resource cleanup verified.

1. Implement a standalone Go harness with reproducible typed data, PostgreSQL
   binary COPY, native Redis pipelines, typed module writes and three ADBC modes.
2. Validate binary decode epochs/signs, Arrow representation and sanitized request
   shape parsing; run the complete local Redis smoke matrix.
3. Verify dedicated host ownership privately, equal resource settings, durability,
   native socket ownership and dynamic batching before accepting measurements.
4. Measure seven repeats after warmup, collect sanitized raw evidence, validate
   campaign completeness and cross-engine data digests, and generate summaries.
5. Document limitations, clean up cloud resources and record observed outcomes.

Local harness unit tests passed. All 24 local Redis smoke cells passed complete
field validation. Eight local 10,000-row Arrow request-shape probes passed; these
nondurable checks are excluded from performance results.

See [intent](intent.md), [spec](spec.md) and
[benchmark documentation](../../../../benchmarks/direct-copy-arrow/README.md).

Dedicated-host outcome: 392 measured trials plus 56 excluded warmups and 48
separate shape probes completed. Every returned field validated, all engine
digests matched, and all expected host/mode/count/index/repeat cells were present.
Direct listener ownership and client network namespace/resource proofs passed.
Go unit tests and go vet passed. See the
[complete results](../../../../benchmarks/direct-copy-arrow/results/2026-12-17/README.md).

Both cloud instances, both root volumes and both network interfaces were verified
terminated/deleted; the owned local Docker fixture was removed. This benchmark change does not modify production driver or module files.
Production fixes are maintained in the separate draft PRs linked below.

Follow-up profiling: 139 cases / 1,608 validated diagnostic operations on two
fresh EC2 instances; same direct-shard network path, CPU/memory/disk settings,
separate plain controls and sampled operations. Read/write CPU, allocation and
flush counters were collected; PostgreSQL source was reviewed at an immutable
release commit. A tested driver conversion-window fix and module one-pass wide
projection are linked from the [profiling report](../../../../benchmarks/direct-copy-arrow/profiling/README.md).
Current standalone typed encoding avoids the historical numeric text roundtrip;
wire-equivalence tests pass, and sealed source archives retain exact historical
benchmark/profiler inputs. No historical timings were rewritten.

Follow-up cleanup also verified both new EC2 instances terminated and both root
volumes and network interfaces deleted. The owned local integration fixture was
removed. CI is green on both code PRs, including all three official clients for
the module.


The merged-main rerun used driver `4dbdb903` and module `130d2dd`, with the
same two-instance, direct-loopback, durable benchmark design. All 392
measured trials, 56 warmups and 48 request-shape probes validated. The
MONITOR parser now recognizes `ARROW.HMGET.PRESENT` in untimed probes.
[Full rerun results](../../../../benchmarks/direct-copy-arrow/results/2026-12-17-merged-main/README.md)


The [patched Redis core rerun](../../../../benchmarks/direct-copy-arrow/results/2026-12-17-patched-core/README.md)
measured the same workload with driver `8b5a7ca0`, module `130d2dd` and the
Redis Open Source 8.8.0 prototype `1579c1a`. The run verified 392 measured
trials, 56 warmups and 48 separate shape probes on two task-exclusive
instances with direct loopback and durable settings.

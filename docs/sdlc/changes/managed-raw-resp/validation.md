# Validation and review

Completed benchmarks/checks 2026-12-08 UTC (started 2026-12-07).
Status: implemented, validated, independently reviewed and cleaned up. Human
maintainer review remains outstanding. [PR #882](https://github.com/redis/redis-adbc-driver/pull/882).
See [intent](intent.md), [spec](spec.md), [plan](plan.md) and the
[study](../../../../benchmarks/olap-release/results/managed-raw-sf01-ec2-2026-12-07/README.md).

## Source and implementation checks

Baseline: `7a076de4420de359162c645771e6be5b275feed6` (resolved #879).
Initial unbuffered experiment: `fe23cbba0f67abc4e0843921af9e96e8096baaf3`.
Intermediate 1-MiB buffer: `0448ced0047a2fd319384c08e3a59ea0efcf6a50`.
Final 16-MiB bound: `2942f9d2ac614a45517fcff6c04d299628d7cf24`.
Later test/report changes must preserve production Go sources at the final pin.

- Full pure Go suite passed after the buffered single-pass implementation; root
  package 57.749 seconds, all packages passed. The subsequent production change
  is the retention bound and its comment; focused cap/ownership and the 24-case
  cancellation matrix passed after that change (26.248 seconds).
- Final focused race run passed (27.649 seconds). `go vet ./...`, native C-shared
  build and generated-function inventory check passed.
- Final parser fuzzing after the buffered single-pass implementation passed:
  9,823 executions over five seconds; the later retention change does not modify
  parsing. Initial raw parser fuzzing also passed 14,395 executions.
- Scalar differential fixtures cover binary/NUL strings, exact values above
  2^53, decimal text, special floats, unsupported/NULL fields, duplicate fields,
  identity lists, verbatim strings, RESP2/RESP3 shapes and attributes. Rows retain
  owned values after the input frame is overwritten or reused.
- Error tests preserve native simple/blob/attributed error classification,
  reject partial or malformed replies, recover cursor IDs for cleanup and prove
  no command replay. Cancellation covers both decoding paths, single/cluster
  clients, zero/minute read timeout, context/owner/deadline cancellation, bounded
  lost-DEL cleanup, maintenance-pool reuse and execution ownership release.
- Capacity tests retain/reuse an ordinary 6-MiB frame, discard buffers exceeding
  16 MiB, and release storage on Close/error. Synthetic transport tests capture
  actual 10,000-row frames and the underlying buffer-capacity overshoot.

## Live and benchmark evidence

A development macOS Software run completed with 1,792 top-level passes, 464
capability/opt-in skips and no failures; three RAM shards and verified active
4x QPF. The final frozen-source Linux EC2 Software suite passed **1,796 top-level tests**,
with **464 capability/opt-in skips and zero failures**. Its
[postflight proof](../../../../benchmarks/olap-release/results/managed-raw-sf01-ec2-2026-12-07/software-validation.json)
records the final source, verified active 4x QPF, six Search workers, `mnp`,
32 connections, three active test shards, RAM/noeviction and verified TLS/RESP3.
The complete raw log is retained privately. The benchmark fixtures separately
have one active primary shard each.
No live suites share a fixture concurrently. Final SSB timing/export completed
before the isolated correctness fixture began on that host.

All three baseline and unbuffered experimental suites completed with full
independent validation on all four products. The intermediate 1-MiB control is
limited to SSB and TPC-H and must remain labeled as partial suite coverage.
All three final 16-MiB suites completed. The
[native evidence audit](../../../../benchmarks/olap-release/results/managed-raw-sf01-ec2-2026-12-07/evidence-audit.json)
passed **6,432** validated outputs across baseline/unbuffered/final, plus **560**
additional outputs in the explicitly selected intermediate control: **6,992**
native outputs total. All data/query hashes, six runtime harness hashes, packages
and saved engine/resource profiles match across comparable passes. The final
[profile audit](../../../../benchmarks/olap-release/results/managed-raw-sf01-ec2-2026-12-07/profile-collection-audit.json)
passed **42 unique executions** across 14 conditions; exact typed multisets and
row counts match across all conditions per query. Copied baseline summaries count
once. Native validation keeps duplicate/NULL semantics with relative 1e-7 and
absolute 1e-6 tolerance, without asserting ordering/exact Arrow physical types.
Final Python checks: **164 tests, 161 passed and 3 optional skips**. The historical
#871 audit still passes unchanged with 6,432 outputs.

## Review decisions

Independent agent reviews found and corrected valid RESP3 attribute handling
before the first source freeze. Later reviews checked the combined upstream
integration, cursor cancellation, buffered ownership/native errors, one-pass
error recovery and the final retention bound; no findings remain in those passes.
The independent cap test passed in 0.902 seconds. Review of the revision profile
comparator and native/profile audit found no issues; 16 focused tests passed and
the historical #871 audit still reports 6,432 validated native outputs.

These agent checks are evidence for review, not human approval. No merge or
release has been performed. Exact-secret/infrastructure publication scanning and
local-link checks passed before final cleanup. Two independent final reviews passed for evidence/provenance and documentation/
reproduction; stale completion notes and a generated control-report link were
corrected. All three owned EC2 instances are verified terminated, the temporary
security group is deleted and no owned root volumes remain. The owned local
Software fixture/network are removed. Raw profiles, test logs, credentials and
operational state remain private. Estimated EC2 compute is **$0.9368**, excluding
storage, IPv4/network, transfer, credits and billing adjustments. See the
[cleanup receipt](../../../../benchmarks/olap-release/results/managed-raw-sf01-ec2-2026-12-07/cleanup.json).

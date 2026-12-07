# Validation and results

Date: 2026-12-07. Requestor: Albert Wong. Author: Codex.
Driver source: `4a641e2f6c42399db0e828330508bca47752e2bd`.
Status: implemented and measured; maintainer review pending in
[PR #869](https://github.com/redis/redis-adbc-driver/pull/869).

See [intent](intent.md), [spec](spec.md), [plan](plan.md),
[results/method](../../../../benchmarks/olap-release/results/sf01-ec2-four-databases-2026-12-07/README.md)
and [reusable scripts](../../../../benchmarks/olap-release/ec2/README.md).

## Requested benchmark checks

Three dedicated EC2 m7g.2xlarge hosts, one suite per host, ran only SF 0.1.
Software RAM's active 4x QPF, six Search workers, mnp routing, 32 connections,
noeviction and active primary were verified before final timing and independently
after it. Postflight also negotiated RESP3 and verified the Redis TLS certificate.
CPU affinity 4–7 and the 8 GiB client cgroup limit were observed in every worker.
Original/translated query SQL, source/query hashes, image/package versions,
complete raw timing records and result-file digests are saved.

| Suite | Queries | Engines | Validated executions per query/engine | Nonpassing final records |
|---|---:|---:|---:|---:|
| SSB | 13 | 4 | 4 | 0 |
| TPC-H | 22 | 4 | 4 | 0 |
| TPC-DS | 99 | 4 | 4 | 0 |

All 2,144 outputs validated through the existing complete-row multiset validator.
The comparison tolerance remains relative 1e-7/absolute 1e-6, with NULLs and
duplicates preserved. Ordering and exact physical Arrow type identity are not
validated. The existing narrow Q78 numeric-rounding reference correction is
explicitly recorded for Redis/PostgreSQL. No validation allowlist was broadened.
No SF 1 or SF 10 benchmark was run. SSB date-only generation restored the fixed
calendar, independently of fact-table scale.

## Dialect and source findings

The initial SSB generator fractionally scaled its calendar. That source was
rejected, separately retained, and replaced with the full current upstream
2,557-day 1992–1998 calendar. Historical 2,556-row calendars are a different
source profile. A new preparation guard rejects a truncated calendar.

PostgreSQL required removing the terminal SQL delimiter inside ADBC's COPY
wrapper and numeric input to two-argument ROUND. ClickHouse needed floating
Decimal division, SQL-compatible ROLLUP NULLs, NULL sample deviation for groups
with fewer than two values, lower-case unquoted identifiers and qualified
columns, plus a floating common supertype for mixed Decimal/Float64 expressions.
All are generic, retained SQL/profile adaptations. An untimed 99/99 ClickHouse
preflight validated before the final frozen timed pass. Earlier attempts remain
separate and do not contribute timing samples. One partial attempt's translated
SQL directory was reused by preflight; its original executed dialect SQL is
unavailable and explicitly not represented by the later exports.

## Saved-script checks

The EC2 controller, bootstrap, pinned dependencies/images, collector and report
generator are saved. Cloud ownership tests cover stale policy declarations,
unapproved teams, creation-time instance/volume tags and rejecting unrelated
instances. Configuration/state and approval references stay outside the repo.

The public bootstrap was exercised on an isolated new SSB fixture on an already
owned EC2 host. Its first resize request exposed POST versus PUT; the script was
corrected and resumed after the already-completed build/fixture stage. All
remaining setup and benchmark stages succeeded: 13/13 queries on all four
engines, all 208 outputs validated. The public controller then verified,
collected and SHA-256 checked the archive and performed the final owned-host
termination. This separate workflow check is excluded from primary timing
aggregates because the original Software server was still resident on that host.
The controller's new-fleet provisioning path was tested offline; the workflow
check reused an already owned host.

## Repository checks

- 132 tests passed; one explicit opt-in cgroup test skipped. Harness and adapter
  tests include source-calendar, numeric metadata,
  dialect export, process/result lifecycle and cloud ownership tests.
- Python/shell syntax, changed documentation links, whitespace and public
  artifact privacy review.
- Independent evidence audit: exact query counts/unique query IDs, four successful
  validations per engine, three timed samples, four typed-file digests, observed
  CPU/memory, immutable query hashes and pre/postflight Software settings.

The cgroup OOM containment test is an explicit opt-in and was skipped; these
benchmark workers shared the bounded client cgroup rather than individual
worker leaves. No Go-driver behavior changed, so no unrelated full Go suite was
run. The new diagnostic privacy assertion checks literal-bearing strings rather
than accidental year-like substrings in timing mantissas/PIDs/digests; exact
whitelist equality remains enforced.

## Cleanup and review

All three EC2 instances are confirmed terminated and the one owned temporary
security group was deleted. Root volumes were configured to delete on
termination. Aggregate estimated compute cost, including setup/reruns/workflow
verification, is recorded without operational identifiers in
[cleanup.json](../../../../benchmarks/olap-release/results/sf01-ec2-four-databases-2026-12-07/cleanup.json).
Actual billing can include storage/transfer and credits.

Self-review covered complete-fetch timing, isolation, metadata-only numeric
conversion, explicit SQL adaptations, failure retention, cloud ownership
boundaries, source/calendar provenance and private-data exclusion. No driver
optimizations or result substitutions were introduced to improve rankings.
Maintainer review is still pending; this record does not authorize a merge.

## Requested bottleneck investigation

The 2026-12-07 follow-up adds a saved-evidence
[investigation](../../../../benchmarks/olap-release/results/sf01-ec2-four-databases-2026-12-07/BOTTLENECKS.md)
and a standard-library diagnostic-summary script. It identifies pipelined
per-row HASH transport, exact-decimal client aggregation/serialization and
selective join/admission paths, while separating source-supported mechanisms
from unprofiled CPU/server/network attribution. No driver behavior was changed
and no new Redis or cloud run was performed. Verified the script against all
134 records with independent expected counts/command totals, compiled it,
checked relative links and whitespace. Proposed optimizations need isolated
profiling and complete-result A/B validation before any speedup claim.

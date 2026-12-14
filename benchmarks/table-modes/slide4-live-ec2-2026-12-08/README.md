# Slide 4: four Redis access modes on EC2

Campaign date **2026-12-08 Pacific**. Native timing UTC window: `2026-12-09T03:25:36.285617+00:00` to `2026-12-09T03:37:36.513352+00:00`. Frozen main source **`47040563dd51f3c4b7f18a0b032516d58333ff04`**, built as `v0.1.0-dev.slide4-47040563`. This is a source build, separate from an official release.

All **60 trials validated**, including **12 warmups / 48 measured trials** and **512 exact typed point results**. The run covers only slide 4's representative point read, wide fetch and insert cases, with one client/writer. It does not rerun the older full one/four-client 324-trial matrix.

| Scenario | Managed ADBC | Unmanaged ADBC | Live ADBC | redis-py + hiredis |
|---|---:|---:|---:|---:|
| Point read, p50 (ms) | 2.989 | 2.872 | 2.687 | 0.200 |
| Fetch 100K rows, total (s) | 5.912 | 11.661 | 13.083 | 18.716 |
| Insert 10K rows, total (s) | 7.656 | 6.107 | 11.608 | 4.775 |


Lower is better. Point cells pool 96 measured latencies per mode; each bulk cell is a median of six scan or three insert trials. All warmups, individual samples, min/max, p95 and worker RSS observations remain in [results](current/results.json) and [summary](summary.json). No failed or incomplete trial is presented as successful.

## Meaning and ownership

Managed ADBC uses driver-owned data and managed statement snapshots. Unmanaged ADBC registers application-owned HASHes and an application-owned Search index. **Live ADBC** uses application-owned HASHes with a **driver-owned Search index** and explicit `adbc.redis.live_tables=true`; it reads/writes the original keys without a managed copy. Redis-py uses HMGET/HSET and equivalent typed conversion. SQL inserts are SQL for all three ADBC modes and pipelined HSET for redis-py. These modes provide different consistency and ownership guarantees.

Read-only unmanaged/live/raw cases share immutable application HASHes, with their respective index managers. Every insert trial prepares a fresh mode-appropriate target/index outside timing. Live registration and full typed SQL readback passed on both the four-column point fixture and the 105-column wide fixture. The recorded live inserts use SQL, not a raw-command stand-in. Schema/registration evidence does not imply a particular internal optimizer plan.

## Fixtures, validation and timing boundaries

Point fixture: 1,000 rows x four columns, identical public generator to the earlier point harness. Reads use known internal row IDs for managed mode and known application keys for unmanaged/live/raw; mapping is outside timing. Each point call includes execute and complete typed fetch/conversion with persistent connections. Lazy first-use transport remains timed.

The new public deterministic wide generator produces 100,000 rows x 105 typed columns (signed integers, strings, dates and microsecond timestamps), with no NULLs. Inserts take the first 10,000 rows, 1,000 rows per API call. [Source SHA-256 and harness hashes](current/results.json) bind the fixture and actual executed scripts. The original private November 18 source bytes are **not reused**. Fixture loading, setup and independent verification are outside timing. Bulk timing includes fresh spawned-worker startup/imports, source conversion/connections, full transfer, scan IPC output, worker shutdown and external-source insert visibility waits.

Validation checks complete Arrow field names/types and duplicate-preserving full values against independently generated data. Every SQL insert final state is queried and checked; application HASH values and ordinals are also checked for unmanaged/live/raw writes. No numeric tolerance or partial-result shortcut applies to these exact fixtures. NULLs, floating-point edge cases, concurrent writers and production capacity are outside this focused workload.

Mode order alternates normal/reverse; three timed point/insert rounds and six timed scan rounds do not establish statistical significance or a universal latency/memory gain. [The November 18 v0.0.29 report](../release-v0029-2026-11-18/report.md) retains its actual values and settings. Different host, wide data, driver build and server memory cap prevent a matched before/after speedup claim.

## Verified environment

One dedicated **EC2 m7g.2xlarge**, 8 vCPU/32 GiB nominal RAM, ARM64 Ubuntu 24.04. Server CPUs 0-3 and **16 GiB** container cap; Linux client CPUs 4-7, **4 GiB**, GOMAXPROCS=4, in the Software server's network namespace. **Redis Software RAM**, one 4-GiB noeviction primary, active **4x QPF**, six Search workers, mnp routing and 32 connections. Verified certificate/hostname TLS and RESP3. Per-trial gates plus [preflight](current/server-preflight.json), [postflight](current/server-postflight.json) and [actual resources/packages/images](current/environment.json) preserve the effective profile.

The initial 8-GiB server cap was insufficient for Software to admit a 4-GiB database, so setup corrected it to 16 GiB before any accepted timing. A first client initialization also found the missing Git metadata utility before creating any timing/application records; its private receipt proves zero samples/HASHes. The saved replay image includes Git and the corrected resource profile. Those initialization diagnostics remain private. All published timings use the same corrected fixture and compiled driver. No failed timed trial was replayed or discarded.

[Canonical compiled dependency proof](current/dependency-proof.json) binds the source pin and actual worker library SHA-256 and rejects replacements/dirty source. [Audit and replay tools](../ec2-slide4/README.md) and [script hashes](scripts.json) are saved. Runtime Go source is unchanged by this reporting branch.

## Cleanup and publication

The owned EC2 instance is independently verified terminated; the task-owned temporary security group is verified deleted. The root volume is verified absent. [Cleanup receipt](cleanup.json). Compute upper estimate **$0.1380**, excluding storage/network and billing adjustments. Credentials, license files, actual infrastructure/ownership/policy identifiers, registration names, full configuration and raw operational receipts remain private.

[Publication checks](publication-audit.json) cover finite JSON, full evidence audit, source/library/script identity, local links, privacy and unchanged historical studies. Documentation/tests and CI results are recorded on the pull request.

Slide 4 now includes the live-mode column. All twelve native table values match the audited summary, the current report hyperlink works, and all 29 slides render. The other 28 slides are pixel-identical. Notes on the six older client-workload slides now distinguish the current slide 4 run from their retained November 18 release evidence. See [slide verification](slides-verification.json).

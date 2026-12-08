# Merged #677/#679/#899: SF 0.1 EC2 rerun

On 2026-12-08, pulled `main` and froze **`4b924c4ddbdc1ba3db09a0a0cca6af12cb2d8584`**. [Merge ancestry verification](source-inclusion.json) confirms #677 (PR #900), #679 (PR #902) and #899 (PR #903) are included. All **134 queries** completed on Redis, DuckDB, PostgreSQL and ClickHouse, with **2,144 fully fetched and validated outputs**: one warm-up and three timed executions per product/query. No SF 1 or SF 10 runs.

Seconds are sums of per-query native complete-fetch medians. Data preparation/loading and independent validation are outside timing. These are informal comparisons, not official TPC scores.

| Suite | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13 | 0.0727 | 2.0777 | 0.2844 | 0.2478 |
| TPC-H, SF 0.1 | 22 | 0.2169 | 24.5546 | 1.2553 | 0.6771 |
| TPC-DS, SF 0.1 | 99 | 1.0833 | 80.0901 | 35.3169 | 4.1160 |

## Compared with the previous saved run

| Suite | Saved #899 Redis | Merged main Redis | Time change | Previous/current |
|---|---:|---:|---:|---:|
| SSB | 4.102873 | 2.077727 | -49.36% | 1.97x |
| TPC-H | 28.307571 | 24.554602 | -13.26% | 1.15x |
| TPC-DS | 91.231810 | 80.090052 | -12.21% | 1.14x |

Negative time change means faster. The previous run is the [#899 changed pass](../issue899-sf01-ec2-2026-12-08/README.md), measured at `3510a074d2a9e2ebf7b99b8bf55d50e2a1aa359c`. It already included #899 but excluded the concurrent #677/#679 merges. This rerun adds those merged changes on fresh fixtures. [Every product/query delta and environment difference](vs-previous-899/COMPARISON.md) is retained; no prior study was overwritten.

This is a **historical fresh-host comparison**, not a paired same-host experiment. It does not isolate individual issue contributions or establish statistical significance. Native validation uses the unchanged recorded numeric tolerance and ordering policy; it does not assert exact Arrow physical types or output order across products. Each run validates against its own independent reference, preserving duplicates and NULLs. Inspect query/source manifests and environment differences before attributing timing changes to the driver.

## Features and actual configuration

Fresh data/index loading ensures #677's RAM TAG mirrors are present. Live [SSB](current/ssb/index-mirror-proof.json), [TPC-H](current/tpch/index-mirror-proof.json) and [TPC-DS](current/tpcds/index-mirror-proof.json) FT.INFO schema readbacks verify mirror attributes map to their own HASH fields and have TAG type. Physical index names are omitted.

| Suite | Indexes checked | Indexes with mirrors | TAG mirrors |
|---|---:|---:|---:|
| SSB | 5 | 5 | 30 |
| TPC-H | 8 | 8 | 19 |
| TPC-DS | 24 | 24 | 189 |

This proves schema availability, not that every query selected a mirrored key demand. #679's join representation and #899's exact decimal scratch are compiled in the measured merged binary with their default eligibility rules. [Native dependency receipts](dependency-audit.json) bind the source pin and actual measured library SHA for all three suites; canonical go-redis `v9.24.2-0.20261208160805-fb01e370b508` has no replacement. Reporting changes preserve the frozen Go tree.

Each suite ran independently on an owned **EC2 m7g.2xlarge** host (ARM64, Ubuntu 24.04). **Redis Software 8.8.0 RAM**, one primary, active **4x QPF**, six effective Search workers, mnp routing, 32 connections, noeviction and authenticated verified TLS/RESP3 were read back before and after timing. Client runs in the Software server's Linux network namespace, avoiding the macOS published-port route. Server CPUs 0–3; client 4–7, 8 GiB and four workers/GOMAXPROCS=4. Redis database 4 GiB/container 16 GiB; PostgreSQL and ClickHouse have 8 GiB caps. Native HASH batching remains disabled. DuckDB is embedded in the client; server/client products therefore have different total resource profiles. Actual image digests, versions, package/resource settings, source/query hashes and worker provenance are saved in each suite's metadata/environment records. PostgreSQL and ClickHouse use their SQL interfaces; Redis uses this driver's SQL/ADBC interface.

## Validation, scripts and cleanup

[Current results](current/RESULTS.md), [evidence audit](evidence-audit.json), [dependency audit](dependency-audit.json), [successful service records](service-completion.json), [publication audit](publication-audit.json) and [cleanup](cleanup.json) are retained. All four engine statuses and four result validations are present per query; all worker exits succeeded without OOM. New schema-proof tests plus the full Python harness passed **198 tests, three skips**. Documentation and privacy/source/link checks are reported on the PR. Production Go code was unchanged for this rerun.

All three owned instances were verified terminated and the task-owned temporary security group deleted. Cleanup rechecked at 2026-12-08T22:10:04.912718+00:00: 1 of three root volumes is confirmed deleted; 2 detached volumes remain in the provider's deleting state. See the [deletion verification](root-volume-deletion-verification.json). Hosts were released after their suite evidence was collected. Compute upper estimate **$0.2070**, excluding storage/network and billing adjustments. Raw operational receipts, credentials, license files, resource identifiers and actual account configuration stay private.

[Replay instructions](RUNBOOK.md), [script hashes](scripts.json) and [change validation](../../../../docs/sdlc/changes/merged-main-sf01-20261208/validation.md).

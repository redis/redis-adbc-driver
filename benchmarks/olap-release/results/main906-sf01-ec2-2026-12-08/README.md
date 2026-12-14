# Main including #906: SF 0.1 EC2 rerun

On 2026-12-08, pulled `main` and froze **`e2080bcfe232b1a494bda2c31792abe4518f2903`**. [Merge ancestry verification](source-inclusion.json) confirms #906 (long IN lists as RAM TAG unions) and #905 (small keyed streamed facts driving dimension demands) are included. The previous run already included #677, #679 and #899. All **134 queries** completed on Redis, DuckDB, PostgreSQL and ClickHouse, with **2,144 fully fetched and validated outputs**: one warm-up and three timed executions per product/query. No SF 1 or SF 10 runs.

The source was frozen before provisioning. Main gained #908 (derived select lists over transient join rows for #679) at 23:01:30 UTC during this EC2 campaign. These measurements exclude #908 and remain pinned to the source above.

Seconds are sums of per-query native complete-fetch medians. Data preparation/loading and independent validation are outside timing. These are informal comparisons, not official TPC scores.

| Suite | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13 | 0.0695 | 2.0288 | 0.2786 | 0.2430 |
| TPC-H, SF 0.1 | 22 | 0.2173 | 23.8779 | 1.1842 | 0.6365 |
| TPC-DS, SF 0.1 | 99 | 1.0836 | 78.2207 | 35.2434 | 4.1451 |

## Compared with the previous saved run

| Suite | Previous main Redis | Main with #906 Redis | Time change | Previous/current |
|---|---:|---:|---:|---:|
| SSB | 2.077727 | 2.028798 | -2.35% | 1.02x |
| TPC-H | 24.554602 | 23.877884 | -2.76% | 1.03x |
| TPC-DS | 80.090052 | 78.220707 | -2.33% | 1.02x |

Negative time change means faster. The previous run is the [merged #677/#679/#899 pass](../merged-main-sf01-ec2-2026-12-08/README.md), measured at `4b924c4ddbdc1ba3db09a0a0cca6af12cb2d8584`. This rerun adds #905 and #906 together on fresh fixtures. [Every product/query delta and environment difference](vs-previous-main/COMPARISON.md) is retained; no prior study was overwritten.

This is a **historical fresh-host comparison**, not a paired same-host experiment. It does not isolate individual issue contributions or establish statistical significance. Native validation uses the unchanged recorded numeric tolerance and ordering policy; it does not assert exact Arrow physical types or output order across products. Each run validates against its own independent reference, preserving duplicates and NULLs. Inspect query/source manifests and environment differences before attributing timing changes to the driver.

## Features and actual configuration

Fresh data/index loading ensures #677's RAM TAG mirrors are present. Live [SSB](current/ssb/index-mirror-proof.json), [TPC-H](current/tpch/index-mirror-proof.json) and [TPC-DS](current/tpcds/index-mirror-proof.json) FT.INFO schema readbacks verify mirror attributes map to their own HASH fields and have TAG type. Physical index names are omitted.

| Suite | Indexes checked | Indexes with mirrors | TAG mirrors |
|---|---:|---:|---:|
| SSB | 5 | 5 | 30 |
| TPC-H | 8 | 8 | 19 |
| TPC-DS | 24 | 24 | 189 |

This proves schema availability, not that every query selected a mirrored key demand. #905's small keyed-fact ordering and #906's long-IN TAG unions are compiled in the measured merged binary with their default eligibility rules. This run does not collect per-query execution traces, so schema availability and source ancestry do not establish which optimization each query selected. [Native dependency receipts](dependency-audit.json) bind the source pin and actual measured library SHA for all three suites; canonical go-redis `v9.24.2-0.20261208160805-fb01e370b508` has no replacement. Reporting changes preserve the frozen Go tree.

Each suite ran independently on an owned **EC2 m7g.2xlarge** host (ARM64, Ubuntu 24.04). **Redis Software 8.8.0 RAM**, one primary, active **4x QPF**, six effective Search workers, mnp routing, 32 connections, noeviction and authenticated verified TLS/RESP3 were read back before and after timing. Client runs in the Software server's Linux network namespace, avoiding the macOS published-port route. Server CPUs 0–3; client 4–7, 8 GiB and four workers/GOMAXPROCS=4. Redis database 4 GiB/container 16 GiB; PostgreSQL and ClickHouse have 8 GiB caps. Native HASH batching remains disabled. DuckDB is embedded in the client; server/client products therefore have different total resource profiles. Actual image digests, versions, package/resource settings, source/query hashes and worker provenance are saved in each suite's metadata/environment records. PostgreSQL and ClickHouse use their SQL interfaces; Redis uses this driver's SQL/ADBC interface.

## Validation, scripts and cleanup

[Current results](current/RESULTS.md), [evidence audit](evidence-audit.json), [dependency audit](dependency-audit.json), [successful service records](service-completion.json), [publication audit](publication-audit.json) and [cleanup](cleanup.json) are retained. All four engine statuses and four result validations are present per query; all worker exits succeeded without OOM. The existing replay/schema-proof Python harness passed **198 tests, three skips**. Documentation and privacy/source/link checks are reported on the PR. Production Go code was unchanged for this rerun.

All three owned instances were verified terminated and the task-owned temporary security group deleted. 2 detached task-owned root volumes have accepted deletion requests and remain in the provider's deleting state; physical disappearance is not yet verified. Hosts were released after their suite evidence was collected. Compute upper estimate **$0.1874**, excluding storage/network and billing adjustments. Raw operational receipts, credentials, license files, resource identifiers and actual account configuration stay private.

[Replay instructions](RUNBOOK.md), [script hashes](scripts.json) and [change validation](../../../../docs/sdlc/changes/main906-sf01-ec2/validation.md).

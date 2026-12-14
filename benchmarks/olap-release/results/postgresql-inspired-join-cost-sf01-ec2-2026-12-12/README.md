# Selective joins, correlated costing, and reusable builds on dedicated EC2

The experiment selected nine SSB, TPC-H, and TPC-DS queries at scale factor
0.1. Each suite had its own dedicated arm64 EC2 instance and used the same
instance for its baseline and candidate phases. Redis Software used TLS,
RESP3, and verified active 4× QPF.

| Component | Baseline | Candidate |
| --- | --- | --- |
| Redis ADBC driver | `ec4faf80` | `8816862d` |
| Redis Arrow module | `08cf03a5` | `a324f365` |

The driver can stop an eligible streamed inner join when two nonempty
independent inputs have disjoint exact keys on a shared fact column. A
separate planner change uses bounded joint statistics to estimate correlated
predicates and composite-key join fanout. The module caches one bounded
immutable join build and checks the current key permissions and page
identities before reuse.

Canonical TPC-DS Q64 remains a workload control. Its filtered item input
is empty at SF 0.1. Driver #966's pinned-index proof cut canonical Q64 from
2,665.48 ms to 31.93 ms in its own study and merged during this experiment.
A synthetic SQL control covers the new case in which each input has
rows and their key sets do not intersect.
[Upstream Q64 benchmark](../postgresql-keyset-joins-sf01-ec2-2026-12-12/README.md)

## Selected SQL queries

| Suite | Validated Redis pairs | Baseline sum of medians | Candidate sum of medians | Change |
| --- | ---: | ---: | ---: | ---: |
| SSB | 2/2 | 47.829 ms | 47.066 ms | −1.60% |
| TPC-H | 3/3 | 213.346 ms | 214.191 ms | +0.40% |
| TPC-DS | 4/4 | 4,486.273 ms | 4,496.096 ms | +0.22% |

DuckDB validated a warm-up and three timed full fetches per phase.
All nine pairs matched that oracle. Canonical Q64 returned zero
rows in both builds. Its median was 2,517.672 ms in the baseline and
2,537.846 ms in the candidate.

## Shared fact-key control

On the TPC-DS host, the same candidate binary ran eight executions per
setting against a fixture with 65,536 fact rows and 16,384 region rows.
The disjoint inputs were independently nonempty. All results validated.

| SQL case | Proof disabled | Proof enabled | Proof receipts |
| --- | ---: | ---: | --- |
| Disjoint input keys | 223.325 ms | 118.026 ms | One per enabled execution |
| Overlapping input keys | 503.059 ms | 504.785 ms | Zero in both settings |

## Correlated statistics control

The SSB host ran `TestArrowProjectionPairCostPreservesSQL` against the
candidate driver and module with verified 4× QPF. The two settings returned
identical SQL rows. The plan reported zero applied correlated pairs with
costing disabled and one with costing enabled. The focused order-selection
unit test verified that the joint estimate changes the order of the two
build inputs. These checks establish planner coverage and result parity.

## Build reuse control

The TPC-H host prepared the same 49,152-row count-only join with a fresh
handle on every execution. In the alternating control, consecutive commands
used different bound payloads. Every result contained exactly 8,192 matches
and the same Arrow digest. Both shapes had 36 timed prepares per phase.

| Prepare pattern | Baseline median | Candidate median |
| --- | ---: | ---: |
| Repeated exact payload | 4.203 ms | 0.238 ms |
| Alternating payloads | 4.209 ms | 3.912 ms |

The module's local hit/miss counters also confirmed exact reuse and misses
after a page replacement or principal change. The Redis Software proxy did
not expose those counters in the dedicated control.

## Cleanup

AWS confirmed all three instances terminated and no benchmark network interfaces remained. At the final check at 4:41 p.m. PT, the last unattached root volume was still in the AWS deleting state.

[Driver PR #968](https://github.com/redis/redis-adbc-driver/pull/968) ·
[Module PR #30](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/30) ·
[Earlier driver PR #966](https://github.com/redis/redis-adbc-driver/pull/966)

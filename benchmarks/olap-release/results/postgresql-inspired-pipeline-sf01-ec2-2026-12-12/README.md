# Arrow probe pipelining and selective aggregation on dedicated EC2

We ran SSB, TPC-H, and TPC-DS at scale factor 0.1. Each suite had a dedicated
arm64 EC2 host. Its baseline and candidate used the same Redis Software
appliance, workload manifests, TLS and RESP3, and verified active 4× QPF.
The driver used the direct Arrow backend. DuckDB checked a warm-up and
three fully fetched timed executions per query. Suite totals sum the
per-query medians.

| Component | Baseline | Candidate |
| --- | --- | --- |
| Redis ADBC driver | `d6730974` | `b3e37717` |
| Redis Arrow module | `24a84616` | `05ee8746` |

The experiment isolates these two changes from the filtered-count and range
pushdown changes that reached main after the benchmark revision was pinned.
The driver PR includes a separate compatibility fix for explicit short
socket timeouts. The benchmark's 60-second statement deadline already takes
precedence over the default five-minute socket timeout.

## SQL suite results

| Suite | Validated Redis pairs | Redis baseline | Redis candidate | Change | PostgreSQL baseline |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 13/13 | 250.761 ms | 230.888 ms | −7.93% | 291.602 ms |
| TPC-H | 22/22 | 11,230.372 ms | 11,047.787 ms | −1.63% | 1,130.422 ms |
| TPC-DS | 99/99 | 50,296.320 ms | 50,267.554 ms | −0.06% | 35,604.239 ms |

All 134 Redis query pairs and the listed PostgreSQL baseline executions
validated. Source, query, and harness hashes matched for every paired run.
The runtime also verified matching effective optimizer and projection
settings. TPC-DS was effectively flat.

[Query-level timings, validation, and experiment samples](results.json)

## Pipeline control

The SSB host ran each query 12 times per setting, alternating the settings
on the same candidate binary and loaded fixture. All results validated.
Each query probed 74 pages. Enabling pipelining merged 18 non-final probes
into nine exchanges and left the final exchange separate, reducing the
number of wire exchanges from 19 to 10.

| SSB query | Disabled median | Enabled median | Change |
| --- | ---: | ---: | ---: |
| Q2.1 | 27.650 ms | 25.393 ms | −8.17% |
| Q2.2 | 19.425 ms | 17.581 ms | −9.49% |
| Q4.1 | 27.696 ms | 25.620 ms | −7.50% |
| Q4.2 | 26.541 ms | 24.828 ms | −6.45% |

## Selective aggregate control

The TPC-H host also ran direct module reductions on four 8,192-row pages.
Each shape and selectivity had 30 timed executions in each build. Both builds
produced matching exact partial digests and used two workers for every timed
execution.

| Shape | Selectivity | Baseline median | Candidate median |
| --- | ---: | ---: | ---: |
| Scalar | 0% | 1.199 ms | 0.607 ms |
| Scalar | 1% | 1.215 ms | 0.682 ms |
| Scalar | 50% | 1.916 ms | 1.929 ms |
| Scalar | 100% | 2.596 ms | 2.806 ms |
| Grouped | 0% | 1.887 ms | 0.617 ms |
| Grouped | 1% | 1.939 ms | 0.750 ms |
| Grouped | 50% | 2.954 ms | 2.493 ms |
| Grouped | 100% | 3.887 ms | 4.204 ms |

The dense synthetic reductions took about 8% longer in the candidate.
TPC-H Q1, a broader grouped SQL query, went from 64.226 to 62.728 ms.
The selective TPC-H Q6 went from 7.109 to 6.405 ms.

All three instances reached the AWS terminated state. The verified cleanup
found zero remaining benchmark root volumes or network interfaces.

[Driver PR](https://github.com/redis/redis-adbc-driver/pull/964) ·
[Module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/27)

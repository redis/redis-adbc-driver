# ClickBench 10M-row pilot: Redis Software Flex v2 on c8gd.metal-48xl

Status: complete pilot with recorded limits. All 43 official PostgreSQL
queries ran against the first 10,000,000 rows of `hits.parquet`, with up to
three trials each. 8 queries completed every trial. 35 reached the 300 s
deadline on trial 1, so their trials 2 and 3 were skipped. This is not
a full-scale ClickBench result (99,997,497 rows), and it must not be ranked
against published entries or against other products.

## Environment

| | |
| --- | --- |
| Host | One c8gd.metal-48xl (192 Graviton4 vCPUs, 384 GiB) in us-west-2 (`usw2-az1`), Ubuntu 24.04, kernel 7.0.0-1021-aws (aarch64) |
| Server | Redis Software 8.2.6-58 in Docker (`redislabs/redis:latest`, RHEL 9.9 image), Redis 8.8.0, Search 8.8.8 |
| Database | Flex v2 with Search on disk (`bigstore_version` 2, `search_on_bigstore`), 1 shard, 64 GiB with 8 GiB RAM, noeviction, TLS, no replication or persistence |
| QPF | Active scaling factor 4: 6 Search workers, `mnp`, 32 connections, read back before loading, before timing and after the last query |
| Flash | Bind-mounted from XFS on one local NVMe instance-store device |
| Route | Linux client on the same instance over loopback TLS; the server container uses host networking (no docker-proxy or NAT); RESP3 |
| Driver | `libadbc_driver_redis.so` built with `make -C go build` from `2a587a05` (`main`, PR #911) with the uncommitted ClickBench harness changes in this branch only; SHA-256 `39a0c792…3d09db`; Flex mode (`adbc.redis.flex=true`), exact aggregate pushdown, 32 automatic query workers |
| Table | Managed table (snapshots), canonical upstream DDL, all 105 columns indexed |
| Trials | Fresh driver connection per trial in a systemd cgroup v2 service, 300 s deadline, 183,075 MiB memory cap; a first-trial deadline skips trials 2 and 3 |

The procedure is [flex-ec2](../flex-ec2/README.md). `run.json` records the
Software readbacks (`software_preflight`, `software_prequery`,
`software_postflight`), placement, schema and query hashes and the upstream
ClickBench commit `e9004587`.

## Load

The load used `managed-streams` with one writer: one Arrow append of the
10M-row prefix, then the driver's index population, publication proofs and
publication. [load/run.json](load/run.json) records it:

| Phase | Seconds |
| --- | --- |
| Source staged (all 10M rows written to private segments) | 1,472 |
| Published (final index populated, proofs passed, root published) | 6,061 |
| Harness validation of the published table (in the query run) | 2,522 |

Index population ran at about 2,400–2,800 rows/s, with the server container
at 400–460% CPU. At the end the database used 44.2 GB (8.3 GB RAM, 35.9 GB
on flash) and the flash directory held 48.6 GB.

That load's own harness validation reached its 20-minute default and was
cancelled, after publication. A single native row-ID read ran at about
4,000 rows/s here (3,400 rows/s in a bounded probe), so the full validation
took 2,522 s, nearly all of it the membership scan. The
query run reused the retained published table (`--reuse-published-result`):
it checked the earlier load's identity and full publication, then reran the
full validation before timing. That validation enumerated every native row
ID (10,000,000, strictly unique), and compared five typed point samples
against an independent DuckDB reading of the source.
`run.json` keeps the reused load under `metadata.reused_load`, and
`load_time` is empty because this session loaded nothing.

## Results

| Query | Trial 1 s | Trial 2 s | Trial 3 s | Hot s |
| --- | ---: | ---: | ---: | ---: |
| Q1 | 0.011 | 0.010 | 0.010 | 0.010 |
| Q8 | 46.532 | 3.498 | 3.380 | 3.380 |
| Q20 | 0.026 | 0.029 | 0.030 | 0.029 |
| Q37 | 82.756 | 9.057 | 8.713 | 8.713 |
| Q38 | 8.432 | 8.456 | 8.456 | 8.456 |
| Q39 | 5.612 | 1.247 | 1.239 | 1.239 |
| Q41 | 1.522 | 1.389 | 1.401 | 1.389 |
| Q42 | 1.692 | 1.627 | 1.624 | 1.624 |

Hot time is min(trial 2, trial 3), with both outputs independently valid.
Q2–Q7, Q9–Q19, Q21–Q36, Q40 and Q43 reached the 300 s deadline on trial 1.
[query-summary.csv](query-summary.csv) lists every query and its SQL.
No timeout is substituted as a latency, and no total or ranking is given.

DuckDB 1.5.6 validated all 24 completed trial outputs against the same
Arrow-decoded 10M-row prefix ([run-correctness.json](run-correctness.json)).
There were no mismatches. The other 105 checks have no output to compare:
35 deadline trials and 70 skipped slots.

In Flex mode, managed reads walk exact row-ID directories and fetch each row
HASH from flash, then filter and aggregate in the driver
([Flex scope](../../../docs/redis-flex.md)). During the query phase, the
server container averaged 641% CPU. The deadline trials' execution
records (`run-raw/q*-1.execution.json`) show how far the full scans got. Q2
and Q3 each processed about 2.1M of the 10M rows in 300 s (about 7,000 rows/s
over 32 directory workers, one Redis command per row), so a full scan would
take about 24 minutes.

The completed queries avoid that scan:

- Q1 reads the snapshot's row count from metadata.
- Q20 is a lookup on the indexed `UserID`.
- Q8 and Q37–Q42 are grouped aggregates. They take the complete Search
  candidates of their filters and read only the 39,262–558,097 matching rows.
  Hot, Q37 read 558,097 rows in 8.7 s.

Q2 has Q8's predicate (`AdvEngineID <> 0`, 202,134 matches) without the
grouping. It used the directory-range aggregate instead, and timed out after
reading 2.1M rows. Later,
[PR #915](https://github.com/redis/redis-adbc-driver/pull/915) changed that
plan choice. On Flex, ungrouped aggregates now read a filter's complete
candidates when they fit the shared budget
([record](../../../docs/sdlc/changes/flex-scalar-aggregate-candidates/validation.md)).
The timings here use driver `2a587a05`, from before that change; this pilot
has not been rerun with it.

## Attempts

Every attempt ran on this host; none of their timings are merged into the
result:

- [attempt1-statement-timeout](attempts/attempt1-statement-timeout/run.json):
  the load's append hit the driver's default 15-minute managed statement
  deadline after 901 s (6,325,390 rows yielded, none acknowledged). The
  harness now gives loader connections a 6-hour deadline
  (`--load-statement-timeout`). The database was recreated afterwards.
- [load](load/run.json): the published load above. Its validation stopped at
  the 20-minute default, so the run timed no queries.
- [attempt3-aborted-relaunch](attempts/attempt3-aborted-relaunch/run.json): a
  wrapper bug dropped the reuse argument, so a relaunch started a new load
  in a new schema. It was stopped with SIGTERM after 630,560 rows, before any
  acknowledgment or publication. `redis-adbc sweep -apply` then deleted its
  625,680 staged private HASHes. Its empty published table remains in the
  database and in the backup. The query run started after that sweep, with
  the database back to the published table's 10,000,000 rows (10,000,036 keys
  in all).

[resources.csv](resources.csv) (query run) and the `resources.csv` files of
the other attempts sample the server container's CPU and memory, flash use
and NVMe use every 30 s.

## Backup and cost

The database was exported after the last query, from 08:19Z to 08:27Z.
It is one gzip RDB file (RDB version 14) of 3,991,008,568 bytes, with
SHA-256 `3f4efd33e9fb2a04be493dbf9ef8391a36c199c01325b029c94615c6e8c528f6`.
`gzip -t` passed. The file and its manifest are in a private, owner-tagged
S3 bucket for retained ClickBench backups, under a new prefix. The upload
used a one-hour federation token allowed only to write under that prefix.
Size and a full SHA-256 readback of the stored object matched.
[backup-manifest.json](backup-manifest.json) records the versions, Flex
settings, namespace and file hash. It holds the published 10M-row table
`clickbench_b8a142fb836c` and the empty table from the aborted relaunch.
No restore has been tested. The S3 location, account and credentials stay
private.

The instance ran 7 h 29 min (01:55:39Z to termination at 09:24:59Z) at
the us-west-2 on-demand price of $9.40608/h: about $70.44. The encrypted
100 GiB gp3 root volume (deleted with the instance) and cross-region copies of
the backup add well under $1, and keeping it in S3 costs about $0.09 a month.
About 53 minutes of that time were idle. The export had finished at 08:27Z,
but the backup stage waited for a status of `exported`, while Software 8.2
reports `succeeded`. That stage now accepts both, and `manifest` writes the
manifest of a finished export. The instance and its security group were
removed after the upload; the backup is the only retained resource.

## Limits

- 10M-row pilot, not ClickBench's full scale; no full-scale Flex load or
  backup exists. The earlier full managed Flex load aborted in native Search
  TAG compaction ([#574](https://github.com/redis/redis-adbc-driver/issues/574)),
  and Search 8.8.8 is still the version here.
- One host for client and server; the server's single shard and 6 Search
  workers bound the scans. The 8 GiB RAM part held about 1.4M of the 10M row
  objects; the rest were read from flash.
- The driver build includes uncommitted harness changes recorded with the
  `+uncommitted-benchmarks-clickbench-harness-changes` commit marker; the Go
  source is commit `2a587a05` unchanged.
- Historical results from other distributions or storage modes are not
  comparable with this pilot.

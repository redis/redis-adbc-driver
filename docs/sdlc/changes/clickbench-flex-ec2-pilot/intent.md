# Intent

2026-12-08/09 (UTC). Requested in a Claude Code session ("run clickbench with
redis flex v2 on ec2 instance. update scripts and save results"), on `main`
`2a587a05`. The user chose a 10M-row pilot on one c8gd.metal-48xl with an S3
backup, and asked that the run be as fast as possible rather than comparable
(no docker-proxy). See [spec](spec.md), [plan](plan.md) and
[validation](validation.md).

## Problem

The ClickBench harness ([run.py](../../../../benchmarks/clickbench/run.py))
targeted Redis Cloud or a self-hosted endpoint. It had no way to verify a
Redis Software database's distribution, Flex v2 settings and active 4× QPF
before timing. Its loader connections inherited the driver's 15-minute managed
statement deadline, and its post-load validation had a fixed 20-minute
default. Both were too short for a 10M-row Flex load. No script provisioned
a Flex host on EC2 for ClickBench.

## Desired outcome

- A `--deployment software` mode that reads the database back through the
  management API before loading, before timing and after the last query.
  It refuses to time without Flex v2 with Search on disk (or RAM),
  active QPF 4 with 6 workers, `mnp`, 32 connections, noeviction and TLS.
- Loader statement and validation deadlines long enough for Flex, an optional
  skip of repeat trials after a first-trial deadline, and reuse of a load that
  published every row when only its validation failed.
- Host scripts for an EC2 Flex run: NVMe flash, host networking, stages for
  fixture, run, validation, backup and S3 upload.
- A recorded 10M-row pilot result with its provenance, attempts, cost and
  backup.

## Exclusions

- No driver change. The Q2 plan choice found here was fixed separately
  ([#915](https://github.com/redis/redis-adbc-driver/pull/915)), and batched
  HASH reads stay off in Flex mode
  ([#919](https://github.com/redis/redis-adbc-driver/pull/919)).
- No full-scale (99,997,497-row) Flex load or ranking against published
  entries.
- No restore test of the backup.
- Infrastructure identifiers, ownership values, the S3 location and
  credentials stay out of the repository.

# Validation

2026-12-09 (UTC). The pilot used driver `2a587a05` (Go source unchanged; the
harness changes are in this change). See [intent](intent.md), [spec](spec.md)
and [plan](plan.md).

## Unit checks

`uv run --no-project --python 3.14 --with pyarrow==26.0.1 --with redis==8.1.0
--with adbc-driver-manager==1.13.0 --with duckdb==1.5.6 python -m unittest
discover -p 'test_*.py'` in `benchmarks/clickbench`: 168 tests passed, with 6
skipped. The skipped tests need a Linux host (systemd isolation). `bash -n`
passed for both EC2 scripts.

## Pilot

The full record is in
[software-flex-c8gd-pilot-10m-2026-12-09](../../../../benchmarks/clickbench/software-flex-c8gd-pilot-10m-2026-12-09/README.md).
In summary:

- Software 8.2.6-58, Redis 8.8.0, Search 8.8.8. Flex v2 with Search on disk,
  1 shard, 64 GiB with 8 GiB RAM. QPF verified active at factor 4 before
  loading, before timing and after the last query.
- Load: 10M rows staged in 1,472 s and published at 6,061 s. Validation of
  the reused table took 2,522 s and found 10,000,000 unique native row IDs,
  with five typed samples matching DuckDB.
- Queries: 8 of 43 completed every trial (Q1, Q8, Q20, Q37–Q39, Q41, Q42).
  35 reached the 300 s deadline on trial 1, and their 70 repeat slots were
  skipped. DuckDB 1.5.6 validated all 24 completed outputs, with no mismatches.
- Backup: one 3,991,008,568-byte RDB file. `gzip -t` passed, and a full
  SHA-256 readback from S3 matched. No restore has been tested.
- Cost: about $70.44 of instance time. The instance and its security group
  are deleted.

## Limits

This is a pilot at a tenth of full scale. Its timings predate
[#915](https://github.com/redis/redis-adbc-driver/pull/915), which changed
Q2's plan choice. No review decision is recorded here; that belongs on the PR.

# Spec

See [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Harness (`benchmarks/clickbench/`)

- `software_api.py`: reads `/bdbs/<uid>` and `/nodes` through the Software
  management API (HTTPS only, CA from `REDIS_SOFTWARE_API_CA` or
  `SSL_CERT_FILE`). `check()` lists every unmet requirement: status active,
  QPF active with factor 4, 6 Search workers, `mnp`, 32 connections,
  noeviction, TLS, and Flex v2 with Search on disk for `--storage flex` or
  no bigstore for `ram`. The readback it returns has no credentials.
- `run.py`:
  - `--deployment software` uses `REDIS_URI` with the self-hosted host rules,
    requires a finite `--deadline`, and records `software_preflight`,
    `software_prequery` and `software_postflight`. Control clients use RESP3.
  - `--load-statement-timeout` (default 21,600 s, 0 unlimited) sets
    `adbc.redis.statement_timeout` on loader and validation connections only.
    Query trials keep `--query-timeout`.
  - `--skip-repeats-after-timeout` records trials 2 and 3 as skipped (null
    seconds) when trial 1 reaches the query deadline.
  - `--reuse-published-result <run.json>` (managed-streams only) skips
    ingestion. `published_load()` requires an untimed, retained result whose
    workers all published, with every requested row acknowledged. Storage,
    driver commit and binary, upstream commit, schemas and source fingerprint
    must match. The full stream validation still runs before timing, and
    `metadata.reused_load` records the earlier load. `load_time` stays empty.
- `isolation.py`: trials receive `SSL_CERT_FILE` and `SSL_CERT_DIR` (when
  set) through `systemd-run --setenv`, and no other environment.

## EC2 scripts (`benchmarks/clickbench/flex-ec2/`)

- `host-setup.sh` formats the first unused NVMe instance-store device as XFS.
  It bind-mounts the containerd and Docker stores onto it, and turns off the
  systemd-resolved stub listener before Docker starts, because Software's DNS
  needs port 53. It installs Docker, Go and uv.
- `run-pilot.sh` stages:
  - `fixture`: driver build, pinned ClickBench, the server on host
    networking with flash on NVMe, and random passwords in a private
    directory.
  - `run`: optionally reuses a published run, stops timing 90 minutes before
    a scheduled shutdown, and samples resources every 30 s.
  - `validate`, `backup` (export, accepting the `succeeded` status) and
    `manifest`.
  - `upload`: AWS credentials on stdin only.

## Checks

- Unit tests for the readback, deployment URI, labels, loader options, the
  skip policy, published-load reuse (identity and every refusal) and trial
  trust paths.
- The pilot itself on Software 8.2.6-58 Flex v2 with verified 4× QPF, with
  DuckDB validation of every completed trial.

## Risks

- `--reuse-published-result` trusts the earlier result file's acknowledgment
  record; the full membership and sample validation is what proves the table.
- A background run ignores SIGINT; stopping it needs SIGTERM and a sweep
  (documented in the flex-ec2 README).

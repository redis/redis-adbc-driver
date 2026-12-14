# ClickBench on Redis Software Flex (EC2)

These scripts run the ClickBench harness ([run.py](../run.py)) against Redis
Software Flex v2 with Search on disk (`bigstore_version` 2, `search_on_bigstore`)
and verified 4× QPF, on one dedicated EC2 host. The database runs in Docker
on the same host as the client. Both sit on the host's local NVMe instance
store.

The default is a **10,000,000-row pilot** (`CLICKBENCH_ROWS`). No Flex backup
of the full 99,997,497-row dataset exists, and the only full managed Flex
load (November 21) aborted in native Search TAG compaction during final
index population ([#574](https://github.com/redis/redis-adbc-driver/issues/574)).
A full-scale run needs an explicit loading objective and a Software build
with that fix. Pilot timings must never be ranked against published
full-scale entries.

## Profile

| Setting | Value |
| --- | --- |
| Database | Flex v2, Search on disk, 1 shard, 64 GiB with 8 GiB RAM (`FLEX_MEMORY_MB`, `FLEX_RAM_MB`), noeviction, TLS, no replication or persistence |
| QPF | Active scaling factor 4: 6 Search workers, `mnp` routing, 32 connections |
| Flash | `/var/opt/redislabs/flash` bind-mounted from an XFS filesystem on one NVMe device |
| Table | Managed table (snapshots), canonical upstream DDL, all 105 columns indexed |
| Load | `managed-streams` strategy, one writer: one long Arrow append, then publication proofs and exact membership validation |
| Driver | `adbc.redis.flex=true`, `adbc.redis.aggregate_pushdown=exact`, automatic query workers, fresh connection per trial |
| Trials | 3 per query in systemd cgroup v2 services, 300 s deadline; a first-trial deadline skips trials 2 and 3 |
| Route | Client on the same instance over loopback TLS; the server container uses host networking (no docker-proxy or NAT), RESP3 |

`run.py --deployment software` reads the database back through the Software
management API before loading, before timing and after the last query
([software_api.py](../software_api.py)). It refuses to start or to time
queries unless the database is active, has 4× QPF with 6 workers, `mnp` and
32 connections, uses noeviction and TLS, and for Flex has bigstore v2 with
Search on disk. The readbacks, including Software, database and Search
versions, are recorded in `run.json`.

## Provision

Before provisioning, follow the company naming and ownership-tagging policy
referenced in [AGENTS.md](../../../AGENTS.md). Apply its required tags in the
creation request, to the instance, volumes, network interfaces and security
group. Use an Ubuntu 24.04 AMI for the instance's architecture, an instance
type with NVMe instance storage, an encrypted root volume that deletes on
termination, and terminate-on-shutdown with a `shutdown -h +<minutes>`
safety stop in the user data. Restrict SSH to the operator's address.

Copy this repository to the host (for example `git archive HEAD`). Without
`.git`, write the copied commit to `SOURCE_COMMIT` at the repository root;
`run.py` records it. Then, as root:

```sh
benchmarks/clickbench/flex-ec2/host-setup.sh
benchmarks/clickbench/flex-ec2/run-pilot.sh fixture
benchmarks/clickbench/flex-ec2/run-pilot.sh run /mnt/nvme/work/results
benchmarks/clickbench/flex-ec2/run-pilot.sh validate /mnt/nvme/work/results
benchmarks/clickbench/flex-ec2/run-pilot.sh backup /mnt/nvme/work/results
benchmarks/clickbench/flex-ec2/run-pilot.sh upload s3://<bucket>/<prefix>/ < <credentials>
```

`host-setup.sh` formats the first unused NVMe instance-store device, moves
`/var/lib/containerd` and `/var/lib/docker` onto it, and installs Docker,
Go and uv. `fixture` builds the driver with `make -C go build` and checks out
the pinned ClickBench commit. It downloads `hits.parquet`, pulls
`redislabs/redis:latest` and starts the database with
[flex-setup.sh](../../../go/flex-setup.sh), using random admin and database
passwords. The server container uses host networking, so the client skips
`docker-proxy` and NAT. Because Software's DNS needs port 53 on the host,
`host-setup.sh` turns off the systemd-resolved stub listener before Docker starts. `run` samples the server container's CPU, memory and flash use
every 30 s into `$CLICKBENCH_WORK/resources.csv`. `backup` exports an RDB
backup to the NVMe backup directory through the management API. When the
export reports `succeeded`, it writes a manifest with the file hashes and total
size, versions, database settings and the ClickBench schema. `manifest` writes
that manifest again for an export that has already finished. `upload` copies
both to S3. It reads three lines from stdin (access
key id, secret, session token): use short-lived credentials scoped to that
prefix, never long-term keys.

### Long loads and reuse

On this profile a 10M-row append took about 25 minutes to stage and 101
minutes to publish, most of it final index population. Loader connections
therefore carry a 6-hour managed statement deadline
(`--load-statement-timeout`; the driver default is 15 minutes). Native
row-ID reads ran at about 3,400 rows/s, so the full membership validation
of 10M rows needs about 50 minutes: `run` allows 2 hours
(`CLICKBENCH_VALIDATION_TIMEOUT`, seconds; `run.py`'s default is 20 minutes).

If a run stops after its load published every row (for example in
validation), time that retained table instead of loading again:

```sh
benchmarks/clickbench/flex-ec2/run-pilot.sh run <new-results-dir> <old-results-dir>/run.json
```

This passes `--reuse-published-result`. `run.py` accepts only an untimed
`managed-streams` result whose workers all published, with every requested
row acknowledged, and the same storage, driver build and commit, schema,
upstream commit and source fingerprint. It reruns the full membership and
typed-sample validation before timing. It records the earlier load's
publication time under `reused_load`, and leaves `load_time` empty.

`run` stops timing early enough to export the database before a scheduled
`shutdown` (`CLICKBENCH_SHUTDOWN_RESERVE_MINUTES`, default 90). A run started
in the background ignores SIGINT, so stop one with SIGTERM. An append
stopped that way publishes nothing. Its staged rows become reclaimable two
minutes later (the snapshot lease). `make -C go adbc-cli` builds the CLI, and
`go/build/redis-adbc sweep -option adbc.redis.flex=true -apply` reclaims them.
Without `-apply`, it only previews what is already eligible. Do this before
timing.

Credentials and host identifiers stay in `$CLICKBENCH_WORK/private`, and
logs stay in `$CLICKBENCH_WORK`; neither belongs in the repository. Copy back
only the results directory. Terminate the instance and delete its security
group as soon as the results (and any backup) are copied off.

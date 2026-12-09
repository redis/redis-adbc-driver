# Repeat slide 4 with live HASH mode on EC2

The focused [harness](../slide4_live.py) compares managed ADBC, unmanaged ADBC,
**live ADBC** and redis-py + hiredis on one dedicated Redis Software RAM fixture.
It runs only slide 4's three representative cases with one client/writer:

| Case | Fixture | Timed samples per mode | Metric |
|---|---|---:|---|
| Point read | 1,000 rows, four columns | 3 rounds x 32 calls | Pooled p50 milliseconds |
| Full fetch | 100,000 rows, 105 columns | 6 | Median complete-process seconds |
| Insert | 10,000 rows, 105 columns, 1,000 rows/call | 3 | Median complete-process seconds |

Each cell also has one warmup: **60 validated trials**, 12 warmups and 48 measured
trials, including 512 checked point results. All typed values, row counts and
multiplicities must match the independently generated reference. Writes verify
the final SQL and application-HASH state. Nothing retries a failed trial.
The [auditor](../slide4_live_report.py) rejects incomplete evidence or absent modes.

## Ownership modes and timing

Managed tables retain managed statement snapshots. Unmanaged registration uses
an application-owned index. Live registration uses `redis-adbc live register`
and `adbc.redis.live_tables=true`: the application owns the source HASHes and the
driver owns its Search index. Redis-py uses native HMGET/HSET and the compatible
application index for full scans. The read-only fixture shares application
HASHes across unmanaged/live/raw clients; each SQL ownership mode keeps its own
index manager. Every insert trial starts from a fresh empty target; live inserts
have the driver-owned index, unmanaged/raw inserts the application index.

Point calls use persistent known-address clients, with setup/mapping excluded.
Timed SQL calls include complete typed Arrow fetch; raw reads include equivalent
typed conversion. Bulk timings include a fresh worker's startup/imports,
conversion/connections, full transfer, IPC output for scans, and shutdown.
External-source inserts also wait for index visibility before stopping the clock.
Fixture loading, setup and independent result validation remain outside timing.
Mode order alternates between normal and reverse, with all trials retained.

The public deterministic generator replaces the old private wide-source bytes.
The 105 columns contain signed integers, strings, dates and microsecond
timestamps, with no NULLs. The point fixture retains the earlier generator.
The November 18 release study is historical context: host, wide data, source
revision and server memory cap differ. Do not claim a matched before/after speedup.

## Private configuration and AWS lifecycle

Use Python >=3.12, boto3 and AWS access. Copy [config.example.json](config.example.json)
outside Git, fill every placeholder and `chmod 600` the file. Before provisioning,
consult the current company naming/ownership policy and authoritative team list,
then record its private reference and fresh timestamp. Name must identify the
owner; owner/team must be approved lowercase values. The controller validates
caller declarations, not the policy itself. Keep policy records, actual tags,
AMI/subnet/security-group/role identifiers, credentials and operational receipts
private. Use an existing verified Ubuntu 24.04 ARM64 AMI, outbound-enabled
restricted security group and SSM instance profile or verified organization
default host management. It creates no network or IAM resources.

The saved controller creates one m7g.2xlarge with IMDSv2, an encrypted 100-GiB gp3
root, creation-time instance/volume ownership tags, delete-on-termination and a
three-hour shutdown/termination fallback. All operations recheck run ownership.
Use a fresh state directory for another campaign:

```sh
uv run --with boto3==1.44.19 python benchmarks/table-modes/ec2-slide4/controller.py \
  --private "$BENCH_PRIVATE" --config "$BENCH_PRIVATE/config.json" provision
uv run --with boto3==1.44.19 python benchmarks/table-modes/ec2-slide4/controller.py \
  --private "$BENCH_PRIVATE" prepare
uv run --with boto3==1.44.19 python benchmarks/table-modes/ec2-slide4/controller.py \
  --private "$BENCH_PRIVATE" status
# Require fixture_ready=true and successful preparation before starting timing.
uv run --with boto3==1.44.19 python benchmarks/table-modes/ec2-slide4/controller.py \
  --private "$BENCH_PRIVATE" run
uv run --with boto3==1.44.19 python benchmarks/table-modes/ec2-slide4/controller.py \
  --private "$BENCH_PRIVATE" status
# Require complete status, 16 point, 28 scan and 16 write trials, run service inactive/success.
uv run --with boto3==1.44.19 python benchmarks/table-modes/ec2-slide4/controller.py \
  --private "$BENCH_PRIVATE" --output "$BENCH_OUTPUT" collect
python3 benchmarks/table-modes/slide4_live_report.py \
  "$BENCH_OUTPUT/current/results.json" --output "$BENCH_OUTPUT"
uv run --with boto3==1.44.19 python benchmarks/table-modes/ec2-slide4/controller.py \
  --private "$BENCH_PRIVATE" terminate
```

Always terminate the owned host after collecting evidence, including failure
cleanup. Recheck the known root volume's physical disappearance separately; an
accepted deletion request or terminated instance does not prove the volume is
absent. Preserve existing network/IAM resources. Delete a temporary security
group only if separately created and ownership-verified for this campaign.

## Effective resource profile and evidence

`prepare.sh` uses `make -C go redis-up`, then requires Software RAM, active 4x QPF,
six Search workers, mnp routing, 32 connections, one 4-GiB noeviction primary,
and verified TLS/RESP3. Software needs a **16-GiB server container cap** to admit
that database allocation on this profile. Server CPUs 0-3; Linux client 4-7,
4 GiB, GOMAXPROCS=4, in the Software server's network namespace. The actual
configuration is rechecked per trial and after the complete run. The client
image includes Git to bind source identity even with a read-only root-owned
checkout and a non-root client user.

Collection exports only result records, sanitized host/image/package resources,
pre/postflight RAM/QPF/TLS/RESP3 checks and compiled canonical dependency proof.
It checks complete base64 transport length/SHA-256 before extraction. Source data,
registration identifiers, full configuration, errors/logs, ownership markers and
credentials remain private. Preserve raw operational receipts and private values
needed for publication scanning **before termination**. Audit JSON/JSONL, links,
all four modes, actual source/library/script hashes and privacy before GitHub.

Run focused offline checks with:

```sh
python3 -m unittest discover -s benchmarks/table-modes -p 'test_slide4_*.py'
```

The [2026-12-08 run](../slide4-live-ec2-2026-12-08/README.md) installed requests
2.32.5, as its environment and script hashes record. The pin is now 2.34.2 for
[CVE-2026-25645](../../../docs/sdlc/changes/cve-2026-25645/intent.md); requests
serves only untimed management-API checks. An exact replay of that run needs its
recorded `requirements.txt`.

Keep historical results unchanged. Publish only the latest client-workload table
in the root README alongside the latest analytical-suite table, each labeled
with its own date/build/environment. Link superseded summaries rather than
mixing old timings into current measurements.

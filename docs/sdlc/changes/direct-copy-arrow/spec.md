# Benchmark specification

Date: 2026-12-17 UTC. Status: implemented and measured.

Use two identical task-exclusive m7g.2xlarge ARM64 instances, with both engines
run sequentially on each host in opposite orders. Servers receive CPUs 0–3 and
16 GiB; clients CPUs 4–7 and 4 GiB. Both data directories use bind mounts on the
same encrypted gp3 root-disk configuration. Durability is Redis AOF always and
PostgreSQL fsync/synchronous_commit/full_page_writes enabled. Read caches are warm.

Client containers share their server's network namespace and target loopback
TCP. Verify the target socket is owned by redis-server or postgres, and require
the Redis target port to equal its native CONFIG port. Never benchmark the
Software database proxy. Use plaintext TCP for both isolated local routes.

Discover ARROW.LIMITS at runtime; keep the merged 4,096-row defaults and account
for byte/value limits. Capture actual Arrow request shapes in separate untimed
probes, and command-count deltas around measured trials. Exclude MONITOR probes
and warmups from throughput summaries. Validate every field of every returned
record and equal cross-engine digests. One warmup and seven measured trials per
host, engine path, total row count and secondary-index setting: 392 measured
trials across seven paths. Report index and API semantic differences explicitly.

See [intent](intent.md) and [plan](plan.md).

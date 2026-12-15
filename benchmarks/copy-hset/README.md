# COPY, pipelined HSET and Arrow bulk ingestion

The [December 15 merged-source rerun](results/2026-12-15-merged/README.md) compares
PostgreSQL typed text/binary COPY, merged fastest Arrow/native live ADBC and raw
pipelined HSET with/without MULTI/EXEC. It retains all 144 matrix trials, exact
validation, command-path evidence, matched settings and cleanup. Run `merged.py`
only on verified exclusive fixtures; `merged_report.py <result-directory>` audits
the archived journals locally.

## Historical December 14 campaign

This campaign uses two fresh, task-exclusive EC2 m7g.2xlarge instances (shared
AWS tenancy). PostgreSQL and Redis Software each get a 16-GiB container on CPUs
0–3. Each persistent local Python client gets CPUs 4–7 and a 4-GiB memory limit.
Both connect through Linux loopback and Docker published ports using verified
TLS certificates and hostnames. Roots are matching encrypted 100-GiB gp3 volumes.

The primary fixture is the first 10,000 rows of the README's deterministic
105-column generator: 49 integer, 32 string, 12 date and 12 microsecond timestamp
columns. Exact stored Redis bytes and complete typed PostgreSQL values are checked
after every trial. Unique row IDs are identical. NULL/concurrent-writer behavior
is covered separately by driver tests, not claimed for this throughput fixture.

PostgreSQL has a primary key on `id`; Redis always has its key dictionary. The
secondary-index control either omits all secondary indexes or creates them before
timing on every field: PostgreSQL B-trees and Redis Search NUMERIC/TAG indexes.
These offer comparable equality/range capabilities, with different physical
structures and collision semantics. There is no deferred index construction.

Both acknowledge only after local durable persistence: PostgreSQL logged tables,
`fsync=on`, `synchronous_commit=on`, `full_page_writes=on`; Redis Software RAM,
one primary/no replica, AOF `appendfsync-always`, active verified 4x QPF (six
Search workers, mnp/32 routing). HSET remains independently atomic per row;
COPY commits a transaction per group. Disk-durable acknowledgment does not make
these transactional guarantees equivalent.

`benchmark.py` tests groups of 1,000 and 10,000 rows. `supplement.py` adds matched
128-row groups and the existing `ARROW.INGEST HASH` create-only command. Every
cell has one warmup and seven measured trials, with deterministic shuffled order.
Inputs are generated before timing. Typed trials include client serialization;
preencoded controls exclude it on both engines. Timing starts on persistent,
already-authenticated clients and stops after durable acknowledgment, with Search
visibility separately reported and included in ready time. DDL, worker startup,
fixture generation, connection setup and independent validation are excluded.
This measures these clients and APIs, not saturated server capacity.

Operational controller state, credentials, policy records, identifiers and logs
stay outside Git. Before provisioning, freshly verify the company policy and
approved team list, then use creation-time ownership tags on all resources.
Run Redis setup with `make -C go redis-up`; verify effective QPF and persistence
before trials. Retain all failures and frozen source hashes. Terminate owned
instances and verify their root volumes disappear after collection.

## Guarded driver transport prototype

The archived prototype's `ARROW.HASHDECODE` command is read-only and keyless. The driver
can opt in with `adbc.redis.arrow_ingest=true` and send final stored row images as bounded Arrow Binary columns, decode them
inside its existing Redis Function, then execute the unchanged native HSETs and
record the existing durable batch outcome. This retains exact values, sparse
NULL omission, ownership/lease/ACL checks, directories, import journals and
publication. Unknown mutation replies resolve the durable outcome without replay.
Native backend and unsupported batches use the established framing before sending.
The module's standalone `ARROW.INGEST HASH` restrictions remain unchanged.

Results and the release decision are recorded in [the report](results/2026-12-14/README.md).

The guarded transport experiment passed its integration checks but measured
2.391 s versus 2.243 s for the established framing in the isolated staged-write
phase (seven measured trials per arm). The 6.6% regression rejects enabling it
for this environment. Patch provenance is archived in [prototypes](prototypes/); module code remains
in the companion internal module repository,
and production code is unchanged from the pulled main revisions. These phase
times exclude publication and are not end-to-end ADBC insertion times.

The preencoded diagnostic prepares row payloads on both engines and also prebuilds
Redis data-command RESP framing. PostgreSQL's COPY/control message construction
remains inside psycopg. Use the typed table for the main end-to-end client/API
comparison; the preencoded table diagnoses encoding overhead and is not an
isolated storage-engine measurement. Redis MULTI/EXEC is an execution batch;
its durability remains tied to the verified AOF policy.

The historical README run disabled Redis persistence and used different index coverage.
Keep its original labels; this campaign is a new matched comparison.

Public evidence omits nonessential internal Search flags while retaining six Search
workers and all timing/fixture values. Full operational records remain private.

Recovery checks are separate from throughput. The Redis fixture accumulates AOF
history across repeated loads; its replay need not resemble a freshly compacted
production AOF. An initial observer saw a transient management-role state after
data readiness. The next observer exceeded its five-minute deadline during replay.
Observation resumed with `recovery.py --resume` without another restart.
Final recovery JSON records whether that resumed observer was used.

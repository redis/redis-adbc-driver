# Validation: doctor table modes

Date: 2026-12-09. Base: `5349bcc`; results apply to the local working-tree change.
Scope: [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Environment

macOS 26 (Darwin 25.6.0) arm64 client; Python 3.14.10, adbc-driver-manager
1.13.0, pyarrow 26.0.1, pytest 9.2.0, redis-py 8.2.0. Native library and
`redis-adbc` from `make -C go build` and `make -C go adbc-cli` at the base commit.
All servers were dedicated Redis Software 8.8.0 fixtures for this change, reached
through Docker published ports and removed after use:

- **RAM:** `make -C go redis-up` (3 shards, Search, TLS), Compose project
  `adbc-doctor-modes`. Setup verified 4x QPF and noeviction. For the release
  check, `scripts/software_partition_tls.py` prepared it as in the release
  workflow (effective 4x QPF, 6 Search workers, `mnp`).
- **OSS Cluster API:** the same setup with `SOFTWARE_OSS_CLUSTER=1`. The
  management API reported `oss_cluster: true`, 3 shards, active 4x QPF and
  noeviction; `INFO cluster` reported `cluster_enabled:1`, which makes the
  driver's `cluster=auto` choose its cluster client.
- **Flex:** `go/flex-setup.sh` (1 GiB with 256 MiB RAM, 1 shard), project
  `adbc-doctor-flex`. The management API reported `bigstore_version: 2`,
  `search_on_bigstore: true`, active 4x QPF and noeviction.

A dedicated **Redis Cloud Pro** test subscription (AWS us-east-1) held one 1 GB
Redis 8.8.0 database with Search, active 4x QPF, no replication, no OSS Cluster
API (`cluster_enabled:0`), plaintext and the `default` user. It was tagged with
its owner, restricted to the client's address, reached from the same macOS
client over the public internet, and deleted after the run (below).

Restricted users were created and deleted through the Software management API
with `SoftwarePrincipals` from `scripts/software_partition_tls.py`; readers used
`scripts/snapshot_reader_acl.py` (the `redis-adbc reader-acl` policy). The
writer profile is the documented
[command profile and key patterns](../../../driver-reference.md#acl-users), with
`~app:*` for the application HASHes. The legacy-schema check used a v0.0.29
shared library built from that tag with `make build`.

## Executed checks

- Before the fix, `pytest -q python/tests/test_doctor.py` without `REDIS_URI`:
  **14 failed, 16 passed, 3 skipped**. The failures were the new cases: mode
  options, CLI `--mode`, and the Flex/existing-index hints (the old output
  printed "Redis Flex is unsupported").
- After all changes, without `REDIS_URI`: **33 passed, 3 skipped** (the live test
  for each mode). With the RAM fixture's `REDIS_URI` (before the last three
  hints): **33 passed**. On Flex, the managed and unmanaged live tests:
  **2 passed** (the live-mode case is refused there by design).
- Doctor CLI runs (`--ca-file`, temporary manifests in `ADBC_DRIVER_PATH`), on
  RAM (13 checks) and on Cluster API (13 checks), all as expected:
  - Fresh database with an application index created before any driver
    connection: default doctor exited 1 with the "Search indexes but no driver
    catalog" hint. Before the fix this fell through to "Search is unavailable".
    `--mode live --check-manifests` then exited 0, and so did managed and
    unmanaged after it. After `FLUSHALL`, the same with `--mode unmanaged` first.
    A foreign-index connection then listed no `redis_foreign` tables: doctor
    registered nothing.
  - With a managed table, a `live register` table, an unmanaged `adopt` table
    and a `redis_foreign` registration present, all three modes exited 0 with
    `--check-manifests`, and each mode's connection read its table.
  - `--offline --mode live` and `--mode shared` exited 2. No output contained
    the password.
- Flex (9 checks): managed and unmanaged exited 0, including next to a
  pre-existing application index (unmanaged first). `--mode live` exited 1 with
  "Flex mode does not support live HASH tables …". Managed and unmanaged tables
  read correctly.
- Redis Cloud Pro, the same doctor CLI scenarios (11 checks, from a scratch
  script not kept in the repository):
  - First run: the database's initial `volatile-lru` policy made every mode
    fail (`snapshot catalogs require maxmemory-policy noeviction`), and doctor
    printed only the generic hint. The setup guide never named this
    requirement. A new hint names the policy.
  - After setting `noeviction` through the Cloud API: **11 of 11 as expected**.
    On an empty database and with one table per mode, all three modes exited 0
    with `--check-manifests`, and each table read correctly (managed 2 rows,
    adopted 3, live 3 plus an INSERT, foreign 3). A pre-existing application
    index made managed doctor exit 1 with the existing-index hint; unmanaged
    then exited 0, followed by managed and live. `--offline --mode live`
    exited 2.
  - With `volatile-lru` set again, doctor exited 1 in all three modes with the
    new noeviction hint. No output contained the password.
- `scripts/check_install_doctor.py` on the prepared RAM fixture: **8 of 8
  passed**, including the new live and unmanaged mode checks.

### Legacy managed `redis_live` schema

Storage format 17 began in v0.0.23 and live tables in v0.0.30, so v0.0.23 to
v0.0.29 write a catalog the current driver opens while still accepting
`CREATE SCHEMA redis_live`. Since v0.0.30, every managed creation path refuses
that name. On RAM and on Cluster API:

- v0.0.29 created `redis_live` with a table and two rows.
- The current driver read the rows on a default connection. Doctor exited 0 in
  managed and unmanaged modes.
- A live connection failed with `redis_live already exists as a managed schema`.
  `redis-adbc live register` failed the same way on Cluster API (not run on RAM).
  `doctor --mode live` exited 1, at first with only the generic hint. After the
  new hint, on both fixtures it named the copy-and-drop fix.
- `CREATE TABLE public.… AS SELECT` copied the rows. `DROP SCHEMA redis_live
  CASCADE` failed on a live connection and succeeded without live tables. Then
  `--mode live` exited 0 and `live register` succeeded.

### Restricted users

Doctor ran in all three modes for each profile, and each mode's tables were read.

- RAM, before any driver connection: the documented writer without
  `+function|load` exited 1 with "Redis denied a command", as the setup guide
  describes. Every other profile below connected; doctor exited 0 in every
  supported mode, whether or not table grants were present.
- RAM, live tables (`redis_live`), by profile:
  - Writer profile alone: every statement, Arrow write and registration failed
    (`live table index is unavailable: NOPERM` or `SCAN failed: NOPERM`).
  - With `~app:*`: these worked:
    - INSERT, and UPDATE/DELETE by `__key` (including an existing row).
    - Arrow `append`.
  - Still with `~app:*` only, these failed with `SCAN failed: NOPERM`:
    - Reads, and UPDATE/DELETE by another predicate (seen on Cluster API).
    - Arrow `create`, SQL `CREATE TABLE`, `live register`.
  - With `+scan` added as well, everything above worked, except
    `live register` (`HKEYS failed: NOPERM`).
  - With `+hkeys` added as well, `live register` and `live unregister` worked.
  - The live index-name pattern `~adbc_live1_{meta}_*` made no difference.
  - Generated reader alone: every live statement failed with
    `failed to read live registration: NOPERM`. With
    `%R~adbc:{meta}:live:1:*` it reached the index and failed without the
    source pattern.
  - Reader with `%R~adbc:{meta}:live:1:*`, `%R~app:*` and `+scan`: reads
    worked. INSERT, UPDATE and DELETE of an existing row, Arrow ingestion,
    creation and registration were refused with `NOPERM`, and the row was
    unchanged. The refused UPDATE/DELETE reported "outcome is uncertain", and the
    refused creation "live registration outcome uncertain".
- RAM, further operations (after `FLUSHALL`, admin-seeded tables, each profile's
  tables dropped by the admin afterwards). Profiles: W0 = writer + `~app:*`;
  W1 = W0 + `+scan +hkeys`; W2 = W1 + `+dump +pexpiretime`; the reader with the
  live read grants, with and without
  `%R~adbc:{meta}:snapshot:17:workspace:*:live_schemas`.
  - Named live schemas: W0 ran `CREATE SCHEMA`, `ALTER SCHEMA … RENAME` and
    `DROP SCHEMA … CASCADE`; its `CREATE TABLE`, `SELECT` and
    `live register -schema` failed with `SCAN failed: NOPERM`. W1 and W2 ran all
    of them, including `DROP SCHEMA … CASCADE` of a schema holding a table and a
    registration.
  - Reader: without the `live_schemas` grant, every named-schema statement
    failed with `snapshot metadata object unavailable: NOPERM`. With it, the
    reader read the admin's named-schema table; its schema and table changes
    were refused at the writer lease. The generated reader policy
    (`go/rbac.go`) lacks this grant.
  - MERGE (insert, then update): W0 failed with `SCAN failed: NOPERM`; W1 and
    W2 inserted and then updated the row. The reader was refused
    (`failed to insert adopted row: NOPERM`); no row was written.
  - `live evolve`: W0 failed with `SCAN failed: NOPERM`; W1 and W2 replaced the
    index. The reader was refused with "live evolution transition outcome
    uncertain", and the index was unchanged.
  - Arrow `create_append`: to an existing table, W0, W1 and W2 succeeded. To an
    absent table W0 failed with `SCAN failed: NOPERM`; W1 and W2 created it, and
    a second call appended. The reader was refused.
  - Arrow `replace`: W0 and W1 stopped with `replacement permission preflight
    failed: NOPERM`, and the admin read the original rows. W2 replaced the rows.
    The reader was refused at the writer lease. The preflight checks
    FT.DROPINDEX, FT.CREATE, DEL, HSET, TYPE, DUMP, PEXPIRETIME and EXISTS
    (`go/unmanaged_replace.go`); the inventory uses SCAN.
  - SQL `CREATE TABLE` with the default `redis_live:` prefix: W1 and W2 were
    refused (`bounded Search reads require FT.INFO permission`), leaving a
    registration in the building state. `live resume` by the same user failed
    with `failed to read the search index: NOPERM`; by the same profile plus
    `~redis_live:*` it completed, and the table read 0 rows.
  - Unmanaged (adopted) and foreign tables: W0, without `+scan`, ran INSERT,
    UPDATE and DELETE by `__key`, UPDATE of an existing row, and UPDATE by a
    non-matching predicate (0 rows); the foreign table took INSERT, UPDATE and
    DELETE by `__key`. So did W1 and W2. The reader was refused at the writer
    lease, and the existing row was unchanged.
  - A first run of this matrix left a resumed `redis_live:` table whose index
    later profiles could not read. Their SQL `CREATE TABLE` then failed with
    `cannot verify that no Search index covers prefix …: N index definitions
    are unreadable` (`go/live_create.go`), and Arrow `replace` with
    `replacement with unreadable index definitions is not supported`
    (`go/unmanaged_replace.go`). The rerun dropped each profile's tables.
- Cluster API:
  - Writer and reader profiles without `+cluster|shards +cluster|slots +command`
    failed in every mode with `failed to connect to Redis Cluster: NOPERM … 'cluster|shards'`.
    Doctor exited 1 with the generic ACL hint; the new hint names the commands
    (unit-tested; the fixture runs used the generic text).
  - With the commands, the writer profile with `~app:*`, `+scan` and `+hkeys`
    passed doctor in all modes. Managed CRUD, live writes and Arrow ingestion
    worked, as did registration, unregistration, and unmanaged and foreign
    reads.
  - SQL `CREATE TABLE` with the default prefix `redis_live:<table>-<id>:` was
    refused (`bounded Search reads require FT.INFO permission`) until
    `~redis_live:*` was added.
  - The generated reader policy includes the cluster commands. With the live read
    grants above it read live, unmanaged and foreign tables, and its managed
    writes were refused at the writer lease. Without table row grants, its
    managed read failed with the documented FT.INFO refusal.
- Flex:
  - The writer profile with `~app:*`, `+scan` and `+hkeys`, with and without the
    cluster commands, got Flex mode from detection. Doctor exited 0 for managed
    and unmanaged, and 1 for live with the Flex hint.
  - That writer ran managed INSERT, UPDATE and DELETE (row-ID allocation) and
    unmanaged/foreign reads without `+eval`. The Flex guide's
    "Writer ACLs require EVAL" was stale; the allocator runs through FCALL.
  - Reader with live read grants and a `public` row grant: it lacks the
    detection permissions, so its connections used default mode, and doctor
    exited 0 in all three modes, live included. In that state:
    - Managed reads failed with "created in Flex mode … require adbc.redis.flex=true".
    - Unmanaged and foreign reads failed with `SEARCH_FLEX_UNSUPPORTED_ARGUMENT
      WITHCURSOR is not supported in Redis Flex`.
    - A live connection opened.
  - With `adbc.redis.flex=true`, the same reader read managed, unmanaged and
    foreign tables, and a live connection was refused as in Flex mode.

### Documentation and hygiene

- Documented: doctor's grant scope, Cluster API and Flex reader caveats in
  [setup](../../../setup.md); live grants for each operation, reader grants and
  the legacy schema in [live HASH tables](../../../live-hash-tables.md#permissions);
  a link from the [read-only user](../../../driver-reference.md#acl-users) section;
  the Flex reader default-mode behavior in [Redis Flex](../../../redis-flex.md#selecting-the-mode).
- EVAL corrected to FCALL in the Flex row-ID note (verified above) and in the
  [unmanaged replacement](../../../unmanaged-arrow-replace.md) and
  [retained storage](../../../retained-partition-storage.md) permission lists
  (code inspection: the Go driver sends no EVAL; those paths run through FCALL
  and FCALL_RO).
- `mkdocs build --strict` after `scripts/prepare_docs.py`, then
  `scripts/check_docs.py`: passed. Change-record links checked; `git diff --check`
  and `py_compile` of the changed scripts passed.

## Limits

- The existing-index hint was reworded after the live runs. The legacy-schema
  hint was checked on both fixtures. The Cluster API hint is covered by unit
  tests only.
- Named live schemas, MERGE, `live evolve`/`resume`, Arrow `create_append` and
  `replace`, and unmanaged SQL writes were checked with restricted users on RAM
  only, not on Cluster API or Flex. Which of `+scan` and `+hkeys` `live evolve`
  needs was not isolated; W0 failed at SCAN and W1 passed.
- The generated reader policy lacks the named-live-schema grant; this change
  documents it but does not change `go/rbac.go`.
- Managed `CREATE SCHEMA pg_x` and `CREATE SCHEMA pg_temp_x` succeeded on RAM;
  PostgreSQL reserves the `pg_` prefix. Documented as observed, not changed.
- A Cluster API profile with only `+cluster|slots` was not tested; the existing
  fallback note in the driver reference stands unverified here.
- Redis Cloud covered one single-endpoint plaintext database with the `default`
  user; restricted users, TLS, the OSS Cluster API and Flex were not run there.
- Cloud cost: created 2026-12-10T06:53:30Z, deleted 07:08:50Z (database and
  subscription both returned 404 afterwards). At the dry-run prices
  ($0.274/h subscription minimum, $0.043/h shard), about $0.08 for 15 minutes,
  or $0.32 if billed for a full hour.
- No CI run, human review or release is asserted.

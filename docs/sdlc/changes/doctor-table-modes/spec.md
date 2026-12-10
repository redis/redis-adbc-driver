# Specification: doctor table modes

Date: 2026-12-09. Source: `5349bcc` plus this change. Status: implemented locally.
Inputs: [intent](intent.md). Execution: [plan](plan.md). Evidence: [validation](validation.md).

## Functional requirements

- `doctor --mode {managed,live,unmanaged}` selects the connection options of that
  table mode. Omitted, it is `managed` and behavior is unchanged apart from the
  OK line naming the mode. `--mode` requires `--uri` or `REDIS_URI` without
  `--offline` (exit 2 otherwise); an unknown value exits 2.
- Options per mode, added to the existing five-second read/write timeouts:
  - `managed`: none.
  - `live`: `adbc.redis.live_tables=true`.
  - `unmanaged`: `adbc.redis.foreign_indexes_mode=unmanaged`,
    `adbc.redis.foreign_indexes=true`, `adbc.redis.foreign_indexes_discovery=existing`.
    `existing` keeps doctor from registering application indexes.
- The mode applies to the direct check and to both `--check-manifests` queries.
  `diagnose(mode=...)` rejects an unknown mode with `ValueError` before connecting.
- Fixed hints, still without raw errors or URI values:
  - "Flex mode does not support live …" → Flex mode excludes live HASH tables;
    use `--mode managed` or `--mode unmanaged`.
  - Other errors mentioning Flex → Flex mode setup failed; Flex v2 with Search on
    disk is required and older Flex builds are unsupported. Never "Flex is unsupported".
  - "… without existing search indexes" → the database has Search indexes but no
    driver catalog; rerun with `--mode unmanaged`, or `--mode live` outside Flex
    mode. Checked before the generic Search hint.
  - "redis_live already exists as a managed schema" → a managed `redis_live`
    schema from a driver before v0.0.30 blocks live tables; copy its tables,
    then `DROP SCHEMA redis_live CASCADE` without live tables.
  - A refused `cluster|shards` or `cluster|slots` → Cluster API clients need
    `+cluster|shards +cluster|slots +command`. Checked before the generic
    "Redis denied a command" hint.
  - "… require maxmemory-policy noeviction" → the eviction policy must be
    `noeviction`; Redis Cloud databases start with `volatile-lru`.
- Doctor checks connection setup, not table grants. The setup guide says so and
  notes that a Flex user without detection permissions passes in default mode.
  The guides document the grants found while validating this change:
  - Live tables, per operation: source key pattern; `+scan` for reads, MERGE,
    predicate writes and creation; `+hkeys` for registration and evolution;
    `+dump +pexpiretime` for Arrow `replace`; a pattern covering default SQL
    prefixes (also for `live resume`); readable definitions of every index for
    SQL creation and `replace`. Read-only users need `%R~adbc:{meta}:live:1:*`
    and, for named live schemas,
    `%R~adbc:{meta}:snapshot:17:workspace:*:live_schemas`.
  - Unmanaged and foreign SQL writes: source key pattern, no `+scan`.
  - The `noeviction` prerequisite in the server requirements.
  - The reserved schema names in the `CREATE SCHEMA` reference.
  - The legacy managed `redis_live` schema and its fix.
  - Flex default-mode behavior for read-only users.
  - FCALL rather than EVAL in three permission lists: the driver sends no EVAL.
- The release's installed-doctor check also runs `--mode live` and
  `--mode unmanaged` against its verified Software TLS fixture.

## Risks

- Doctor in live or unmanaged mode creates the snapshot catalog in import mode on
  a database without one, as that mode's first client connection would. The setup
  guide already states that online checks perform normal metadata setup.
- Unmanaged HASH adoption tables need no connection option; `--mode unmanaged`
  covers foreign-index registrations, and the default check covers adopted tables.

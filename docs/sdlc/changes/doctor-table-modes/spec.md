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
    driver catalog; rerun with `--mode live` or `--mode unmanaged`. Checked before
    the generic Search hint.
- The release's installed-doctor check also runs `--mode live` and
  `--mode unmanaged` against its verified Software TLS fixture.

## Risks

- Doctor in live or unmanaged mode creates the snapshot catalog in import mode on
  a database without one, as that mode's first client connection would. The setup
  guide already states that online checks perform normal metadata setup.
- Unmanaged HASH adoption tables need no connection option; `--mode unmanaged`
  covers foreign-index registrations, and the default check covers adopted tables.

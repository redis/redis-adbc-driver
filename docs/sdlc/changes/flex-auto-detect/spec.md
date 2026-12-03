# Specification

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

Amended by [flex-detect-acl](../flex-detect-acl/intent.md): the probe moved to
`adbc:flex-probe:<uuid>`, and a permission check now runs before it.

## The option (`adbc.redis.flex`, database)

| Value | Meaning |
|---|---|
| `auto` (default) | Detect Search on Flex when a connection opens (below). If it is detected, behave exactly as `true`; otherwise as `false`. |
| `true` | Flex mode, as before: the positive capability probe, then the stopgap. Also usable on RAM databases. |
| `false` | Default mode. Never probes. |

- Any other value is refused (`InvalidArgument`).
- The database's `GetOption` returns the configured value (`auto`, `true` or `false`).
- A connection's `GetOption(adbc.redis.flex)` returns the mode it runs in:
  `true` or `false`.

## Detection (`auto` only)

When a connection that initializes Search capabilities opens (every
connection except reader-only retained-result ones), after `FT._LIST`
succeeds, the driver sends one `FT.CREATE` of an empty, uniquely named index:

```
FT.CREATE adbc-flex-probe:<uuid> ON HASH PREFIX 1 adbc-flex-probe:<uuid>: SCHEMA n NUMERIC SORTABLE
```

It is sent once, never replayed, and no key is written. It uses the
`adbc-flex-probe:` namespace that Flex mode's capability probe already uses. Its
reply decides:

| Reply | Result |
|---|---|
| `OK` | **Not Flex.** The driver drops the probe index (`FT.DROPINDEX`, once). If the drop fails, opening fails, naming the index. |
| A direct native error containing `Disk index does not support` | **Search on Flex.** |
| Any other direct native error (for example `NOPERM`, an unknown command, or an older Flex build's `not supported in Redis Flex`) | **Undecided:** default mode. Not remembered, so the next connection probes again. |
| Anything else: a transport or context error, or an error that wraps or joins a reply | **Unknown.** The index may exist, so the driver tries to drop it once (bounded, result ignored). Opening fails with an I/O error naming the index. |

Only a direct native reply counts (no `errors.As` unwrapping), as for other
capability decisions.

This detects Search on Flex (the management API's `search_on_bigstore`), not
Flex v2 storage (`bigstore_version` 2). A Flex v2 database whose Search keeps
RAM indexes accepts SORTABLE, so it gets default mode.

- **Remembered per database handle.** A Flex or not-Flex result is kept for the
  handle's later connections, which don't probe again.
- **Search on Flex detected:**
  - live tables, and foreign indexes outside unmanaged mode, are refused, as
    with `true`;
  - the Flex worker defaults apply;
  - the positive capability probe runs. A failure fails opening, as with
    `true`, with no fallback to default mode.
- **Not Flex, or undecided:** default mode, as with `false`.

## Other entry points

- **Operations that dial the database directly** (`dialHashes`: HASH adoption,
  live registration and evolution, operation control) resolve the mode the
  same way. Live registration refuses Flex by the resolved mode.
- **Worker defaults.** `query_workers` and `query_worker_budget` default to
  32 when the connection runs in Flex mode. The database's `GetOption` for
  them reports the Flex default once Flex has been detected or set.

## Removed: older Flex builds

The project owner asked for no backwards support (2026-12-02). Flex mode is for
Flex v2 with Search on disk; older Flex builds are unsupported.

- The legacy default-mode guard is removed. It sent `FT.AGGREGATE` to a missing
  index and refused default mode when the reply said `not supported in Redis
  Flex`, which only older Flex builds sent. Default mode no longer sends it.
- Detection doesn't match that older refusal either.
- The HASH check (`InspectHashes`, `redis-adbc check`) used the guard for its
  `server.flex` field and for a Flex blocker on every checklist, which
  described older builds. On 8.2.6 Flex it reported `false` and never blocked.
  It now reports the resolved mode and has no Flex blocker: copies and
  managed-copy imports run in Flex mode, as they did with `true`.

## Permissions

With `auto`, writers need `FT.CREATE` and `FT.DROPINDEX` on
`adbc-flex-probe:*`, as Flex mode already requires. A user without
`FT.CREATE` gets a direct `NOPERM`, so the probe is undecided and the user
keeps default mode: read-only users on Flex must set `adbc.redis.flex=true`.

## Unchanged

- Everything Flex mode and default mode do once selected.
- Reader-only connections.
- Explicit `true` and `false`.

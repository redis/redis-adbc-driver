# Intent

2026-12-03; branched from #788's `3ab5042d`, for main after #788's merge
(`3ef259a2`). Fixes #790.
See [spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

A connection must be in Flex mode to read a table created in Flex mode, and
both ways of selecting Flex mode created objects:

- `adbc.redis.flex=auto` (the default) creates and drops a probe index. Since
  [flex-detect-acl](../flex-detect-acl/intent.md), a user who may not do that
  keeps default mode for the connection.
- `adbc.redis.flex=true` runs Flex mode's capability probe, which creates a
  plain index and writes, searches, reads and deletes a HASH under
  `adbc:flex-probe:*`.

So the documented read-only user (no `FT.CREATE`, no `HSET`) couldn't read
Flex tables at all. With `auto` it got default mode, which refuses every query
on a plain-index table. With `true` the connection failed at the capability
probe's `FT.CREATE`, and the refusal was logged. The same held for a driver
user without access to the probe's keys.

The default-mode refusal was also garbled: `experimental Flex mode does not
support plain-index tables require adbc.redis.flex=true`. It said Flex mode
doesn't support the table, when the table needs Flex mode, and it didn't name
the table.

## Desired behavior

- With `adbc.redis.flex=true`, a user who may not run the capability probe
  connects in Flex mode, reads Flex tables, and is sent nothing its ACL would
  refuse. Its ACL still refuses writes.
- Users who may run the probe still run it, as before.
- Default mode's refusal names the table and the option, and says when this
  connection's detection was inconclusive.

## Exclusions

- `auto` still can't decide for a user who may not create the detection index;
  such a user sets `true`. A read-only way to decide needs a signal from the
  endpoint, requested upstream.
- The detection rule (one SORTABLE probe, only a direct native refusal
  decides, never resent) is unchanged.

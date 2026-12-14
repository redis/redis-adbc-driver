# Intent: doctor checks for every table mode

Date: 2026-12-09. Source: `5349bcc` plus this working-tree change.
Requestor: user in this chat; implementation: Claude. Status: implemented
locally, not reviewed or released. See [spec](spec.md), [plan](plan.md) and
[validation](validation.md).

## Problem

The user asked whether `python -m adbc_driver_redis doctor` works for all three
[table ownership modes](../../../managed-vs-unmanaged-tables.md). It opened only
the default (managed) connection, with no way to set the options live HASH table
or unmanaged foreign-index clients use:

- Live clients set `adbc.redis.live_tables=true`, which Flex mode refuses and
  which adds a connection-time `redis_live` namespace check. Doctor could pass
  where those clients fail.
- Live and unmanaged connections create the snapshot catalog next to existing
  application Search indexes; a managed connection refuses such a database. On a
  fresh application database doctor failed for users whose own connections work,
  with the misleading hint "Search is unavailable".
- Any error mentioning Flex printed "Redis Flex is unsupported", although Flex
  mode supports managed tables and unmanaged registrations.
  [setup.md](../../../setup.md) also still listed Flex as unsupported.

## Outcomes and scope

Let doctor check the connection options of each table mode, give actionable hints
for the mode-specific refusals, and correct the Flex wording. Exclusions: no new
mode-specific queries, registrations, DDL or sample data; no ACL profile
checks per mode; no change to driver behavior or options.

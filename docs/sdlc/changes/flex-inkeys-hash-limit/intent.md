# Intent

2026-12-03; base: #795's branch (`12d9a0c7`) merged with `main` (`d6410842`).
Fixes [#796](https://github.com/redis/redis-adbc-driver/issues/796). See
[spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

On Flex, a SQL read of an unmanaged table skipped source HASHes of about 8 MiB
or more, with no error. Flex mode has no row directory for unmanaged data: it
SCANs the source prefix and asks the application index whether each key is a
member with `FT.SEARCH <index> * INKEYS 1 <key> LIMIT 0 0`. Direct `__key`
lookups use the same check. On Search on Flex that count is 0 for such HASHes,
so the driver dropped them. #796 reproduced `SELECT COUNT(*)` returning 3 of 5
rows; RAM returned 5.

With the 24 MiB Flex row ceiling (#795), unmanaged INSERT could also write a
row that the driver's own reads then skipped.

## Findings

Measured with `redis-cli` and the driver's tests on the Flex test database
(Redis Software 8.2.6-58, Redis 8.8.0, Search 8.8.8; 1 GiB, 256 MiB in RAM),
index `SCHEMA n NUMERIC`, `redis-cli` in the server container and Go tests in a
Linux container in the server's network namespace:

- **What counts.** The limit is the HASH's serialized (RDB) size: one type
  byte, the field count, then a length prefix and the bytes of each field name
  and value (small integers use 2 bytes). INKEYS matched at exactly 8,388,608
  bytes and missed at 8,388,609, with 2, 3 and 1,002 fields. Field names count
  (a 1 KiB name moved the boundary); the key name doesn't (a 1,030-byte key
  moved nothing). TTLs on two of three fields lowered the largest matched value
  by 11 bytes: 8 bytes of metadata and one per field.
- **Which write.** The write that takes a HASH over the limit leaves a document
  INKEYS never matches: one 9 MiB HSET, an 8 MiB HSET, two 4.5 MiB HSETs, or
  1 MiB HSETs at the step that crossed 8 MiB. HGET and HGETALL don't change it.
  A later write while the HASH stays over 8 MiB (1 MiB growth steps beyond the
  crossing one, or an unchanged `HSET n 1`) makes INKEYS match again. So does a
  write that shrinks it. A HASH loaded by an index's initial scan matched at
  9 MiB. A write from a Redis Function counts the same way: the unguarded
  unmanaged UPDATE function growing an 8 MiB − 1 KiB blob to 9 MiB left a HASH
  INKEYS didn't match.
- **Duplicates.** Each rewrite of a missed HASH leaves the earlier document in
  the index: `FT.SEARCH <index> *` listed 13 documents for 7 keys, with the
  rewritten keys more than once. The driver's test saw 7 documents for 5
  HASHes after rewriting the two missed ones.
- So a HASH that INKEYS misses this way is over 8 MiB when it is read.

The issue's "8 MiB of field values or more" is close but not exact: names and
length prefixes count, and the count of 0 depends on the crossing write, not
on the size alone.

## Desired behavior

- A Flex read of an unmanaged table either returns a HASH over 8 MiB (when
  INKEYS matches it) or fails with an error that names the limit. It never
  silently omits one. The check is bounded and decided only by direct replies.
- Flex mode refuses an unmanaged INSERT row whose HASH would reach 8 MiB,
  before sending it, and an unmanaged UPDATE that would grow a HASH to 8 MiB or
  more, before writing it.
- Retained partition capture of application-index and foreign sources, which
  uses the same INKEYS check, gets the same protection in Flex mode.
- Default mode is unchanged: INKEYS matches every HASH on RAM.

## Exclusions

- Search on Flex itself, and the duplicate documents it keeps (reported
  upstream).
- Application writes that take a HASH over 8 MiB. Reads that reach such a
  HASH fail, as above, until a later write.
- Live tables, which Flex mode refuses.
- Telling a missed HASH from one an index FILTER rejects: both fail reads that
  reach them when over the bound.
- Managed tables: their Flex reads take candidates from queries without INKEYS
  or scan exact directories (#796). Managed HASH adoption and managed foreign
  imports, which also use the check, are refused in Flex mode.

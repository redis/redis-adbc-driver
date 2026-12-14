# Intent

2026-12-03; base `main` (`ed78ae0e`). Fixes #785. See [spec](spec.md),
[plan](plan.md), [validation](validation.md).

## Problem

On Flex, a managed row write at the documented 64 MiB single-row packet
ceiling fails in Redis, before the driver's function runs:
`keys and arguments would exceed Lua memory limit`. The same write passes on
a RAM database. `TestSnapshotUtilitySingleRowByteBoundary` fails on Flex.

## Findings

Measured on the Flex test database (Redis Software 8.2.6-58, Redis 8.8.0,
Search 8.8.8; 1 GiB, 256 MiB in RAM) and its RAM companion on the same
cluster, with a throwaway no-writes function:
- RAM accepted every size tried, up to 80 MiB of arguments.
- Flex refused a call when its keys and arguments, plus what the Lua heap
  already held, came to more than about 57.5 MiB. With the heap collected
  first (about 1 MB), the largest accepted total was 59,276,800 bytes
  (56.5 MiB) for 1, 2 and 14 arguments, 59,261,440 for 256 and 59,051,520 for
  4,096.
- Without a collection first, garbage from an earlier call counted: a 32 MiB
  call failed right after a 31 MiB one.
- Back to back, with five small calls between and no collection, the heap
  before each call still held the previous call's arguments. Twelve calls
  each at 16, 20, 24, 26 and 28 MiB all passed; at 30 MiB, 8 of 12 were
  refused. At 32 MiB the heap was empty before every call and none were
  refused, so a 32 MiB ceiling would still fail rows just under it.
- `CONFIG GET *lua*` shows only `lua-time-limit`. Whether the limit follows
  the database's RAM portion isn't established.

## Desired behavior

In Flex mode the driver refuses a Redis Function call that carries more than
a documented ceiling of keys and arguments, before sending it, so rows at the
ceiling are written and larger ones are refused by the driver. Default mode
is unchanged.

## Exclusions

- The server's limit itself, and other Flex databases' sizes. A heap that
  other scripts fill can still make the server refuse a smaller call; that
  refusal stays a direct, non-replayed error.

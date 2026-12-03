# Spec

2026-12-03; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

- **Bound.** `flexHashBytes` = field names and values + 24 bytes per field +
  32 per HASH. It is at least the serialized size: each length prefix is at
  most 5 bytes for a Redis string, and TTL metadata adds 8 bytes plus at most 9
  per field. A HASH is at risk when the bound reaches `flexInkeysHashBytes`
  (8 MiB, 8,388,608 bytes), the largest size INKEYS matched.
- **Size function.** `flexHashSizeLua`, a read-only Redis Function (FCALL_RO,
  `no-writes`), measures one key: `{0}` when it is not a HASH; `{2}` once the
  bound reaches the limit; else `{1, cursor, bytes}`. The first call adds
  `32 + 24 * HLEN`; each call then runs HSCAN NOVALUES (COUNT 128) and HSTRLEN
  until the limit, the end of the HASH, or a budget of 1,024 units (one per page
  and per field). No value is returned. HSCAN may repeat a field; that only
  raises the bound.
- **Read check** (`flexInkeysMisses`). In Flex mode, every key whose singleton
  INKEYS count is 0 is measured, pipelined per membership batch (at most 128
  keys). Unfinished keys continue from their cursor in later rounds, checking
  cancellation before each round, up to 65,536 rounds. A key is excluded only
  after `{0}` or a complete `{1, "0", bytes}` with `bytes` under the limit and
  not below the previous round's. `{2}` fails the statement with
  NotImplemented, naming the key (`%.256q`). Any reply error, wrong shape, or an
  outer pipeline error fails with an I/O error; nothing is retried.
- **Where.** `flexUnmanagedMembers` (scans, direct `__key` lookups, unmanaged
  partitions and the registration probe), when the store is in Flex mode.
  `retainedCapture.members`, when its store is in Flex mode. Default mode keeps
  a count of 0 as non-membership, with no extra commands.
- **INSERT.** In Flex mode, `writeSourceKeyRows` (unmanaged SQL INSERT and
  unmanaged Arrow writes; live writes, which Flex refuses) computes the bound of
  each row's fields and values. At or above 8 MiB it returns InvalidArgument,
  `<mode> INSERT row reaches 8 MiB; ...`, before the row's pipeline is sent,
  with the acknowledged count of earlier pipelines, like the 24 MiB check before
  it. A row over 24 MiB keeps that diagnostic.
- **UPDATE.** In Flex mode, `updateUnmanagedRows` checks every change before
  writing any row, then writes each row with `flexKeyRowUpdateLua`, which is
  `keyRowUpdateLua` (unchanged) with `flexKeyRowSizeLua` between its checks and
  its writes. `flexKeyRowSizeLua` computes how the change moves the bound,
  using HEXISTS and HSTRLEN on the changed fields (a field both set and deleted
  ends deleted; a repeated field's last value decides). A change that doesn't
  grow the bound is allowed without measuring. Otherwise it adds
  `24 * (unchanged fields)` from HLEN, then HSCAN NOVALUES and HSTRLEN of the
  unchanged fields until the limit, the end, or a budget of 8,192 units. It
  returns -2 at or above the limit (InvalidArgument, `unmanaged UPDATE would
  grow HASH %.256q to 8 MiB or more; ...`) and -3 when the budget runs out first
  (NotImplemented); a refused change writes nothing. The check before writing
  is `flexKeyRowCheckLua`, the same computation in a read-only function
  (FCALL_RO, `no-writes`), pipelined per 128 changes: 1 allows a change, 0
  leaves a non-HASH to the update, and an error, an outer pipeline error or
  any other reply fails the statement. A refusal while writing rows adds
  `; earlier row changes may have applied` after the first row. Default mode
  keeps `keyRowUpdateLua` and sends no check.
- **Permissions.** Flex reads that meet a non-member also need FCALL_RO and
  TYPE, HLEN, HSCAN and HSTRLEN on the key. A refusal fails the read. Flex
  UPDATE also needs FCALL_RO, TYPE, HEXISTS, HSCAN and HSTRLEN.
- **Unchanged.** A HASH that INKEYS matches is read at any size. Managed
  tables, default mode, and the 24 MiB row-call ceiling.

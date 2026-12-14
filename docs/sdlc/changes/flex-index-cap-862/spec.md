# Spec

2026-12-07; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Contract

**Recognizing the cap.** `isSearchDiskCreation(err)` is true only for a direct native reply (the error itself implements `RedisError()`) whose text is `SEARCH_DISK_CREATION` or starts with `SEARCH_DISK_CREATION `. A wrapped or joined error, plain text, or a transport or context error is never taken for one: it can hide a lost reply. Only disk-index creation returns that code, so the reply proves that the server runs Search on disk and that no index was created.

**Detection** (`detectSearchOnFlex`, `adbc.redis.flex=auto`). A direct `SEARCH_DISK_CREATION` reply to the probe's `FT.CREATE` is `flexDetected`, like the SORTABLE refusal, and is remembered for the database handle. Nothing is dropped or resent. Other outcomes are unchanged. This deliberately changes the `other refusal` case of `TestFlexDetectionReplies`, which pinned that reply as undecided.

**Capability probe** (`configureSearch`, Flex mode). It now returns a `flexProbe`: `flexProbeNone` (default mode), `flexProbePassed`, `flexProbeNotPermitted`, or `flexProbeIndexCap`. When the probe's `FT.CREATE` gets a direct `SEARCH_DISK_CREATION` reply, the connection uses Flex mode without the probe (`flexProbeIndexCap`) and Open logs a warning through the database logger. Nothing was created, so nothing is cleaned up. Any other probe error still fails the connection. Unmanaged HASH adoption reports the skip as a checklist warning that names the cap. The cost: that connection's plain-index capabilities go unchecked, on a server already shown to run Search on disk.

**Resource error.** `indexCreateError(ctx, err, msg)` replaces `wrapRedis(err, msg)` at the driver's `FT.CREATE` sites: table creation, TRUNCATE, final snapshot indexing, the early Arrow append index, compaction output, rekey, ALTER TYPE, unmanaged creation and dedicated replacement. For a direct `SEARCH_DISK_CREATION` reply it returns SQLSTATE `53000` (insufficient_resources, ADBC `IO`) with:
- the call site's message, then "Search on disk refused a new index: every disk index, empty ones included, reserves write buffer within the database's Search memory, and the shard has no room for another";
- `FT._LIST shows N indexes`, from one `FT._LIST` with a 1 s bound (left out if it fails);
- the remedies: drop unused tables, `redis-adbc sweep -apply`, more RAM; and the native reply.

Any other error is `wrapRedis(err, msg)` as before (compaction keeps returning its raw error). The refused command is not resent.

**Reclamation.**
- `reapSnapshotBudget` reports progress: a retired manifest or a claimed data prefix, without an error. When the compaction step's leading reclamation progresses, the step reports progress, so the worker takes its 5 ms active cadence instead of waiting 1 s.
- The orphan-index reaper still drops at most one orphan per pass. After a drop it checks again on the next pass instead of in 5 s, and the pass counts as progress.
- `Close` stops the worker with `closeSnapshotCompactor`. After the worker releases its compaction lease, it runs `reapSnapshotStep` until a step makes no progress or 1 s after the stop began (`snapshotCloseDrain`), then closes its client. That ends within `stopSnapshotCompactor`'s 2.5 s join window. Tests and other callers of `stopSnapshotCompactor` don't drain.
- The ownership protocol, writer fences, pins, retirement scripts and `claim_data` re-claiming of an interrupted prefix are unchanged. Reclamation stays best effort.

**Field budget.** `flexIndexFieldBudget = 90`. `indexCreateArgs` gives a Flex plain index TAG key mirrors for its eligible integer columns, in column order, while it has room: one attribute each for `__rowid`, the deletion marker (snapshot prefixes), the imported source key and every indexed column, then mirrors up to 90. `keyTagMirrorBudget` depends only on the table's columns and flags, so every segment, compaction output and rekey layout of a table mirrors the same columns. `keyTagIndexed` already uses a mirror only when every index of the table has it, so a column past the budget keeps the NUMERIC union. Tables of up to 44 integer columns are unchanged; a 64-column table of integers (129 attributes before) has 90, with mirrors on its first 24 integer columns. `indexAttrArgs` (FT.ALTER, TRUNCATE's attribute comparison, live and adopted indexes) still adds a mirror to an eligible column; only `indexCreateArgs` applies the budget.

## Checks

- Unit (`go/flex_detect_test.go`, `go/flex_index_cap_test.go`, `go/flex_key_tags_test.go`, no Redis):
  - `TestFlexDetectionReplies`: a direct `SEARCH_DISK_CREATION` reply (with and without text) is `flexDetected` with no drop; a longer code is undecided; wrapped, joined and plain-text forms are undecided and drop the index once. It fails on `main`'s detection.
  - `TestFlexDetectionRemembered`: the cap result is remembered.
  - `TestFlexCapabilityIndexCap`: a direct reply gives Flex mode without the probe after exactly `FCALL_RO` and `FT.CREATE`; wrapped, joined, plain-text and other refusals fail the probe.
  - `TestIndexCreateErrorDiskCap`: 53000, the message parts and one `FT._LIST`; without the count when `FT._LIST` fails; other errors keep their I/O error and send nothing.
  - `TestKeyTagMirrorFieldBudget`: attribute counts and mirrored columns for narrow, wide, at-budget, one-past, no-room and past-budget tables, the same mirrors for another layout, the source key's attribute, and none in default mode.
- Flex integration (`REDIS_FLEX_URI`, `go/flex_index_cap_integration_test.go`): `TestFlexIndexCap` fills a 256 MiB fixture's shard to the cap with empty filler indexes, then checks that auto detection gives Flex mode, `adbc.redis.flex=true` opens without leaving a probe index, a table still reads, `CREATE TABLE` fails with 53000 and the message parts, `DROP TABLE` and `SweepReleased` work at the cap, and with four slots freed a table can be created again. Before the fix, auto gave default mode and `true` failed to open.
- The `^TestFlex` tests on the 256 MiB fixture, the Flex `REDIS_URI` suite (`flex-uri-suite.sh`, 512 MiB) and CI's Software RAM layout (4 snapshot and 3 ordinary shards) cover the reclamation and budget changes.

## Risks

- `Close` can take up to 1 s longer when retired data is waiting; it does not wait at all when there is none.
- A client that matched the I/O error text `failed to index final snapshot rows` at the cap now gets 53000 with a longer message.
- Key demands on integer columns past the budget use NUMERIC unions (2–30 ms per term on SF1 `lineitem`, #677). TPC-H and SSB tables have at most 17 columns and are not affected.

## Open questions

1. The budget is a constant whose comment records the measurement (one shard, 256 MiB of RAM). The issue asks whether it should be an option instead.
2. ClickBench's `hits` table has 105 columns. If the Flex loader indexes them all, its indexes pass the onset even without mirrors.
3. May final indexing wait for one bounded reclaim pass after a `SEARCH_DISK_CREATION` refusal and retry the same `FT.CREATE`? A direct refusal proves nothing was created, so the retry replays nothing. But CLAUDE.md keeps row and index GC out of the snapshot admission path, and final indexing runs after the input has been read. Not done here.

# Validation

2026-12-02; base `d76ee305` (main). See [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Environment

- **Database:** a dedicated Redis Software 8.8.0 RAM database (no bigstore) with one shard,
  `noeviction` and TLS.
- **QPF:** the management API reported 4x active, with 6 Search workers, `mnp` routing and
  32 connections, before testing.
- **Client:** `go test` in a Linux `golang:1.27.4-bookworm` container that shares the
  server's network namespace (no Docker published port), on a macOS ARM64 host.
- **Command:** `-p 1 -run '^TestSQLRekeyDbtPattern$' -v`.

## Cause

- **Instrumented run:** the test logged the table's segments around the same-name rename.
  The compactor was stopped, so nothing compacted unexpectedly.
  - The rename left the segment list unchanged: four segments of 4, 1, 1 and 1 rows. It does
    not rekey.
  - The connection's background compactor still ran, at `-count=20`. In all 20 runs the
    table still had those four segments at the first read.
- **Compaction forced between the reads:** reproduced the reported failure exactly. The
  segments became one 4-row segment, under the same access ID with a new data ID:
  `renaming to the same name moved the rows from "<access>~public:{meta}:snapshot:17:rows:c8bf…:"
  to "<access>~public:{meta}:snapshot:17:rows:c3ae…:"`.
- **Compaction and a reap forced after the writes:** failed in both runs with
  `run N: 0 keys under "<base prefix>" after writes, want 4`.
- **Unchanged test at `-count=20`:** 18 passed and 2 failed, both with `renaming to the same
  name moved the rows`.

## With the change

| check | result |
|---|---|
| compaction forced between the reads, `-count=3` | 3 of 3 pass |
| compaction and reap forced after the writes (base pinned), `-count=3` | 3 of 3 pass |
| temporary mutation: same-name `RENAME TO` rekeys when `rename_rekey` is on | fails: a compacted 4-row segment became a fresh layout |
| `-count=20` | 20 of 20 pass, 8.7 s |
| `-count=100` | 100 of 100 pass, 43.3 s |
| `-count=1 -run TestSQLRekey` (20 tests) | all pass, 0 skipped |

- The forcing hooks and the mutation were temporary and are not committed.
- `gofmt -l` and `go vet .` are clean. Unit-only
  `env -u REDIS_URI go test -count=1 -p 1 ./...` passes.

## Not established

- A full-package RAM run was not repeated. The failure was seen once in a full run on #788,
  and its second full run passed.
- The drain processes any other table queued for compaction, within the helper's existing
  15-second budget, as other rekey and compaction tests already do.
- Flex was not run. The test uses the default RAM SQL path.

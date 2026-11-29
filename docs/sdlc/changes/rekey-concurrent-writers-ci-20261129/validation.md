# Validation and review

Date: November 29, 2026. Author: Claude Code. [Intent](intent.md),
[spec](spec.md), [plan](plan.md). Human review pending.

## Hosted evidence

- Scheduled Test run 45973212895, job 140418530742
  (`linux-arm64-software-cluster-go-1`, source `e57172a7`): `TestSQLRekeyConcurrentWriters`
  failed after 6.75 s at the "intervening source change or verified writer
  admission" wait. Every other test in that shard passed. The next scheduled run
  passed.
- [#661](https://github.com/redis/redis-adbc-driver/issues/661) records earlier
  arm64 occurrences (run 45508137511, and a rerun in #599).

## Local fixture

A dedicated Redis Software RAM fixture (Compose project `adbc-rekey-cw`, its own
ports), started with `software-setup.sh`: Redis 8.8.0, 3 shards, Search. Every
test command ran through `software-setup.sh --exec`, which gates on active 4x QPF,
6 Search workers, `mnp` routing, 32 connections and `noeviction`. The client was
macOS ARM64 using Go from `go/go.mod`, connecting over the Docker published port.
The fixture was removed with `make redis-down` after the runs.

## Diagnosis

Temporary instrumentation (not committed) recorded the catalog state when the
wait succeeded in four passing runs on the parent. Each time, the paused rekey's
writing pin carried `catalog:true`, the writer was pending, the source had 4 or
5 segments, and a background compaction moved from `copy` to `install`. The wait
ended on that install gate, never on a source change.

## Checks

- Before the helper change, the new `no_compaction_in_flight` subtest failed
  3 of 3 times with the hosted message (`timed out waiting for intervening
  source change or verified writer admission`). `overlapping_compaction` passed
  3 of 3 times.
- After the change, both subtests passed 3 of 3 times. Each pass logs
  `observed backpressure=true`.
- `go test -race -count=50 -p 1 -timeout=30m -run '^TestSQLRekeyConcurrentWriters$' .`:
  PASS (186.9 s). All 50 top-level runs and 100 of 100 subtests passed, with
  no data race reports and zero skips.
- `gofmt -l go/rekey_integration_test.go`: clean. `go vet .` reports only an
  existing copylocks warning in `live_ingest_creation_integration_test.go`.

## Review

Test-only change; production admission, compaction and rekey code are
untouched. The added condition is the server's own `admit_ingest` refusal,
checked against the paused rekey's exact pin, with an HSCAN proof that no
writer holds ingest admission for the table. No deadline is lengthened and no
retry, sleep or skip is added. In `overlapping_compaction`, the new condition
usually ends the wait on its first poll. The changed-input path therefore
depends less on catching a source change during the pause, but the 40001
handling and all row, rejection, physical-output and reclamation assertions
still run.

Not covered locally: the hosted arm64 runner. The success criterion in #661
(arm64 ordinary shards green across several hosted runs) needs scheduled runs
after merge.

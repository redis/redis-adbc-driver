# Validation

2026-12-05; see [intent](intent.md), [spec](spec.md) and [plan](plan.md). The branch is rebased onto `main` `6bd7e3f5`, which includes #841's suite runner and #839's SQLSTATE checks in the refusal helpers.

## Local checks (macOS, no Redis)

On the combined branch: `gofmt -l` prints nothing, `go vet .` passes, and the package compiles (`env -u REDIS_URI go test -count=1 -run XXX_NONE .`).

## Group runs (EC2)

Each group was written in its own worktree and tested on one dedicated EC2 m7i.4xlarge (x86_64, 16 cores, 61 GiB, us-west-2, Ubuntu 24.04.5, Docker 29.1.3, Go 1.27.4). Every group had its own two fixtures there, both Redis Software 8.2.6-58 with Redis 8.8.0:
- **Flex:** from `flex-setup.sh`, verified as Flex v2 with Search on disk, 1 GiB with 256 MiB in RAM, 1 shard and active 4x QPF.
- **RAM:** from `software-setup.sh`, 3 shards, passed its 4x QPF gate.

The tests ran on the host with `go test -count=1 -p 1 -run …` on `main` `7706e8fc`. Before the change, on Flex, every one of the group's tests ended at a refusal skip. `TestSQLRenameDuringDrop` reported a pass, but every subtest skipped.

| Group | Tests | Flex after | RAM after |
|---|---|---|---|
| A | 34 | 3 pass; 31 run their independent checks and end at the asserted refusal; no failures | all pass |
| B | 18 | 13 pass; 4 skip, two after their new checks (`TestSQLNarrowExactScan`'s Flex plan skip, `TestSQLTagOlderTables`' refusal) and two unchanged refusals; `TestSQLWideHashFetchBothAPIs` failed in its setup INSERT, before the changed code, when the 256 MiB fixture's shard crashed (signal 11), as the unchanged test also did | all pass |
| C | 25 | 11 now pass, and `TestSQLRenameDuringDrop` still passes with every subtest skipped; 13 end at the asserted refusal, 2 of them after new checks; no failures | all pass |

The last RAM run of group C came before one Flex-only edit to `TestSQLKeyPrefixesNotReused`.

## Whole-suite runs (EC2)

Host: a third m7i.4xlarge of the same build.
- **Flex fixture:** new, from `flex-setup.sh` with #841's sizing (2 GiB with 512 MiB in RAM). The runner verified Flex v2 with Search on disk, 1 shard, noeviction and active 4x QPF.
- **Tree:** these tests on `main` `1b995195`, with #841's runner copied in (both #841 and #839 were unmerged then).
- **Comparison:** #841's final run of the same base without this change, on an identical new fixture.

**Flex, the root package's `REDIS_URI` suite** (05:09–06:10 UTC, 60.1 minutes): 1,606 top-level tests passed, 578 skipped and 3 failed. 158 refusals were asserted, against 186 without this change.

| The 77 tests | Without this change | With it |
|---|---|---|
| pass | 2 | 28 |
| end at a refusal or Flex plan skip | 75 | 48, most after new checks |
| fail | 0 | 1 (`TestSQLWideHashFetchBothAPIs`, below) |
| subtests passed | 21 | 36 |

The three failures:
- `TestSQLTagLongValues`: the listed upstream defect.
- `TestSQLRekeyKilled/committed`: the child didn't reach its crash boundary within the old wait. `main` made that wait a 3-minute liveness bound in `13b16454`, after this tree's base.
- `TestSQLWideHashFetchBothAPIs`: with 512 MiB its Flex setup passed for the first time. Its explicit-range case then expected the positional HASH/Arrow fetch, which Flex mode doesn't select on a snapshot overlay. `snapshotIndexable` is false in Flex mode, so the range stays a residual. This was a missing Flex expectation in this change, not a driver bug. `76db8d80` makes that case and its stream expect no positional fetch in Flex mode; the stream's rows are still checked. Default mode runs the same assertions.

**RAM:** `make -C go test-software` on the same tree, on #841's final-run host, ran against a new `software-setup.sh` database (3 shards) that passed its 4x QPF and noeviction gates. Every package was `ok`, the root package in 976 s.

### After the rebase onto `main` `6bd7e3f5`

These ran on the same host and the same Flex fixture (2 GiB with 512 MiB in RAM), with `flex-uri-suite.sh` and a `GO_TEST_RUN` selection:
- **The 77 tests and `TestSQLRekeyKilled`, at `ea3dcba8` (before `76db8d80`)** (06:10–06:19 UTC): 29 passed, 48 skipped and 1 failed; with subtests, 68 passed, 56 skipped and 1 failed. `TestSQLRekeyKilled` passed (246 s in all) with `main`'s 3-minute liveness bound on its child. The one failure was `TestSQLWideHashFetchBothAPIs`, at the same explicit-range expectation as above, after its setup passed in 109.6 s.
- **`TestSQLWideHashFetchBothAPIs` with `76db8d80`, in Flex mode** (06:19–06:22 UTC): passed in 127.5 s, and the checker reported no unexpected or stale failures.
- **The same test on RAM:** a new `software-setup.sh` database (3 shards) passed its 4x QPF gate, and the test passed in 10.2 s. It still selected the positional fetch for the explicit range (`hashFetch=true`).

On 256 MiB fixtures, the same 5,000-row setup INSERT crashed the shard in every run: group B's, and the whole-suite runs for #839, #840 and their `main` base. 512 MiB fixtures completed it in all four runs here: #841's base run (which then ended at the ALTER TABLE refusal), the whole-suite run, the rebased selection and the fix check. That supports #841's 512 MiB minimum for the runner.

## Cost and ownership

The group runs' host ran 2.2 hours (about $1.77) and also served #841's and #839's runs. The whole-suite host had also run #839's Flex suite first. It ran 2.6 hours (about $2.09) and was terminated at 06:22 UTC, after its results were copied off. Both were tagged with the company's ownership tags at creation.

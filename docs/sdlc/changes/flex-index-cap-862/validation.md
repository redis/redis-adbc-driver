# Validation

2026-12-07, on `main` `4a641e2f` plus this change (uncommitted at the time of the runs). See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

The EC2 runs used copies of the working tree made before a final `gofmt` fix. Their Go sources match the final tree file for file, apart from one blank line in `go/snapshot.go`.

## Local (macOS, no Redis)

| Check | Result |
|---|---|
| `gofmt -l .` in `go/` | no files |
| `go vet ./...` | clean |
| `go run ./internal/cmd/genfunctions -check` | passes |
| `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...` | every package `ok` |
| The spec's unit tests (`TestFlexDetectionReplies`, `TestFlexDetectionRemembered`, `TestFlexCapabilityIndexCap`, `TestIndexCreateErrorDiskCap`, `TestKeyTagMirrorFieldBudget`) | pass |
| `TestFlexDetectionReplies` (its file up to that test) against `main`'s `go/` | fails only on the two cap cases, `search on flex at the index cap` and `bare disk creation code`: `main` leaves them undecided (`detection 0`) instead of detecting Flex (`2`). Every other case passes. |

## Hosts and fixtures

- **Hosts.** Two AWS EC2 m7i.4xlarge hosts (us-west-2), Ubuntu 24.04, Docker, one for the Flex fixtures and one for the RAM fixtures. The tests ran on the hosts, against Docker published ports.
- **Flex fixtures.** `flex-setup.sh`: Redis Software 8.2.6-58, Redis 8.8.0, `bigstore_version` 2 with `search_on_bigstore`, one shard, 1 GiB with 256 MiB or 512 MiB in RAM. Each setup verified effective 4x QPF and printed its verification line, for example `Verified: Redis 8.8.0, bigstore_version 2, search_on_bigstore, 1 shard(s), 1024 MiB with 256 MiB in RAM, 4x QPF; Software 8.2.6-58`.
- **RAM fixtures.** `software-setup.sh`: Redis 8.8.0, three shards, Search. Setup refuses to finish without effective 4x QPF (active, scaling factor 4, 6 Search workers, `mnp` routing, 32 connections) and noeviction, and every fixture finished it.

## Flex

| Run | Result |
|---|---|
| `go test -count=1 -p 1 -race -run '^TestFlex' -v .` on a 256 MiB fixture (`REDIS_FLEX_URI`) | `ok`, 27.9 s: 80 passed, 15 skipped, 0 failed. `TestFlexIndexCap` passes (4.4 s). The skips are opt-in profiles, failover/restart, RAM-only and `REDIS_SNAPSHOT_URI` gates. |
| `flex-uri-suite.sh` (the root package's `REDIS_URI` suite) on a 512 MiB fixture | 1,628 top-level tests passed, 583 skipped, 1 failed; with subtests 3,650 passed, 1,086 skipped, 1 failed. The failure is the known `TestSQLTagLongValues` (`scripts/flex_uri_known_failures.txt`), so the script passes. |

### The suite at 256 MiB, change and `main`

`flex-uri-suite.sh`, with a test-only copy that lowers its 512 MiB RAM floor to 256 MiB (51 disk indexes). The change and `main` (`4a641e2f`) ran on two fresh 256 MiB fixtures on the Flex host, in parallel (20:15Z–21:58Z).

| | Change | `main` |
|---|---|---|
| Duration | 82 min | 103 min |
| Top-level tests | 1,549 passed, 578 skipped, 85 failed | 1,583 passed, 581 skipped, 44 failed |
| With subtests | 3,549 passed, 1,075 skipped, 98 failed | 3,578 passed, 1,084 skipped, 45 failed |
| Top-level failures at the cap (`SEARCH_DISK_CREATION`) | 83 | 39 |
| Other failures | `TestHashDiscover` (below) and the known `TestSQLTagLongValues` | `TestPendingCleanupUsesCompleteHashInput` (timeout), `TestSQLRekeyKilled/committed`, `TestSQLRekeyTakeoverWait`, `TestSQLWideHashFetchBothAPIs`, and the known `TestSQLTagLongValues` |

- **Both reach the cap at the same point in the suite.** `main` first fails at `TestSQLEmptyInSetOverlayReadsNothing`, 40 minutes in. The change fails two tests earlier, 31 minutes in.
- **`main` left the cap sooner.** Its 39 cap failures are consecutive and took 49 s, ending at `TestHashDiscover`. The change's 83 ran from 20:46:55 to 20:52:26, with the passing `TestHashInspect*` and `TestHashScan*` tests in between. When `TestHashDiscover` ran (20:49), the change's discovery listed 51 driver row prefixes with indexes, 50 of them belonging to no table. That extra output is why `TestHashDiscover` failed.
- **The change's errors name the cap.** For example: `Search on disk refused a new index: … FT._LIST shows 51 indexes. Drop unused tables, reclaim retired driver indexes with redis-adbc sweep -apply, or give the database more RAM: SEARCH_DISK_CREATION … (53000)`. `main`'s say `I/O: [redis] failed to index final snapshot rows: SEARCH_DISK_CREATION …`.
- **`main`'s wide-table test hung its shard.**
  - `TestSQLWideHashFetchBothAPIs` ran for 253 s and ended with `published snapshot index is unavailable: EOF`, then `missing or unsupported snapshot catalog`. The restarted shard had lost the database's contents: it held no keys afterwards.
  - The change's run had no hang, and `TestSQLWideHashFetchBothAPIs` passed.
  - `main`'s rekey and pending-cleanup failures didn't occur with the change. These runs don't establish why.

So in this pair, the change made the 256 MiB suite fail more, not less. It does not keep the suite below the cap. The pair is a weak comparison, though:
- The two suites shared one host, and their timing diverged: `main` reached the cap 9 minutes later than the change did.
- Reclamation runs only while connections are open, so the time that elapses, not only the test order, decides how many indexes are waiting.

### Reclamation at close, change and `main`

A test-only measurement on a fresh 256 MiB fixture, run one tree at a time: change, `main`, then change again. It was a temporary `TestReclaimMeasure`, not committed.
- 12 short-lived connections each create, fill (2,000 rows), update and drop a table, with the compaction worker on. `FT._LIST` is counted before and after each connection closes.
- Then one idle connection is sampled every second.

| | Indexes left after each close | Close time | Idle reclaim to 0 |
|---|---|---|---|
| Change (two runs) | 0 after all 24 closes | 0.09–0.18 s | 1 s |
| `main` | 1 after 10 closes, 2 after 2 | 0.00–0.15 s | 1 s |

The close-time drain works as specified for this load. It doesn't explain the suite's longer stretch at the cap.

### Second pair, with an index timeline

The first pair's setup again, in parallel on two fresh 256 MiB fixtures (22:07Z–23:52Z), with `FT._LIST` counted on each fixture every 5 s.

| | Change | `main` |
|---|---|---|
| Duration | 91 min | 105 min |
| Top-level tests | 1,594 passed, 582 skipped, 36 failed | 1,624 passed, 582 skipped, 2 failed |
| With subtests | 3,612 passed, 1,085 skipped, 36 failed | 3,624 passed, 1,085 skipped, 2 failed |
| Top-level failures at the cap | 33, from 22:41:51 to 22:42:59 | none |
| Other failures | `TestHashDiscover`, `TestPendingCleanupUsesCompleteHashInput` (timeout, 226 s), and the known `TestSQLTagLongValues` | `TestSQLWideHashFetchBothAPIs` and the known `TestSQLTagLongValues` |
| Most indexes in `FT._LIST` | 51 (22:41:50–22:43:07) | 34 |

- **The timelines mostly agree.** At the same test the two counts are usually equal, and where they differ the change's is usually lower. For example, 1 against 13 and 23 around the 180th and 240th tests, and 7 against 34 near the 1,800th.
- **The change climbs in one stretch.** Over the 188 tests from `TestSQLExactSums` to `TestSQLFunctionsArgCounts`, the change's count rose from 1 to 51 in 3.5 minutes. Then 33 tests failed at the cap.
  - In the same tests `main` stayed at 19 or fewer.
  - The short tests from `TestSQLPushdownSumNulls` to `TestSQLExpressionTraversalAggregateScopes` ran at similar speeds in both trees. Through them `main` held 0 or 1 index, while the change held 5 to 8.
- **`main` stalled in the middle of that stretch.**
  - Its three partitioned-aggregate tests took 301, 611 and 338 s. The change took 21–40 s for them, and `main` 24–53 s in the first pair.
  - Meanwhile its count fell from 19 to 7, so `main` reached the rest of the stretch with fewer indexes waiting.
- **`main`'s wide-table test hung its shard again.** It ran for 323 s and failed with `EOF`, then `missing or unsupported snapshot catalog`. The change's passed in 95 s, as in the first pair.
- **Two failures swapped trees.** `TestPendingCleanupUsesCompleteHashInput` timed out in the change's run and passed in `main`'s, the reverse of the first pair. `TestHashDiscover` failed in the change's run again. It listed retired driver row prefixes whose indexes were still registered.

### The climbing stretch alone

The same 188 tests through `flex-uri-suite.sh`'s `GO_TEST_RUN`, change and then `main`, each on a fresh 256 MiB fixture, with `FT._LIST` counted every second and an 11-minute test timeout (23:58Z–00:21Z).

| | Change | `main` |
|---|---|---|
| Top-level tests before the timeout | 97 passed, 13 skipped | 94 passed, 12 skipped |
| `TestSQLFlexPartitionedAggregate` | 98 s | 111 s |
| Most indexes in `FT._LIST` | 8 | 9 |

- **Both trees hung at the same test.** `TestSQLFlexPartitionedAggregateHavingInLists` ran until the timeout in both: 8 minutes for the change and 8 for `main`. The goroutine dump shows a partitioned scan's HASH fetch pipeline waiting for replies. This is the test that took 611 s in `main`'s second-pair run. In the full suites it otherwise took 24 s.
- **Neither tree climbed.** Up to the hang the counts were alike: at most 8 for the change and 9 for `main`. In the second pair the change had 40 by the same test. So the stretch's own tests don't reproduce the climb. It needs the earlier suite: what that left to reclaim, its timing, or both. These runs don't tell which. For example, `TestSQLExactSumsIssue`, which comes just before the stretch, ran for 24 minutes (change) and 26 minutes (`main`) in the second pair.

### Conclusion

- **Across both pairs the change failed more tests at the cap than `main`:** 83 against 39, and 33 against none.
- **The intent's reclamation outcome is not met at 256 MiB.** Retired indexes are not reclaimed as fast as they appear in the full suite. The change holds fewer indexes than `main` for most of the suite. In the second pair it reached the cap in one stretch, where `main` stalled for 21 minutes and stayed below it.
- **The runs don't establish whether the change retains indexes longer anywhere.** Both pairs ran the trees in parallel on one host, the stalls fell in different places, and the stretch alone shows no difference.
- **What did work as specified:**
  - The cap's errors (53000 with the count and remedies).
  - Detection and opening at the cap (`TestFlexIndexCap`).
  - The close drain under its microbenchmark.
  - The field budget: no wide-table hang in the change's runs, against two in `main`'s.
- **`TestSQLFlexPartitionedAggregateHavingInLists` can hang on both trees on this fixture.** That is outside this change.

## Redis Software RAM, CI's layout

Four snapshot shards with `-race` and `REDIS_SNAPSHOT_URI`, then three ordinary shards, through `software-setup.sh --exec python3 ../scripts/ci_go_suites.py run --suite <suite> --shard <i> --shards <n>`, then `ci_go_suites.py verify` (18:53Z–19:14Z).

| Run | Result |
|---|---|
| Snapshot shards 0–3 | `ok` (390 s, 413 s, 404 s, 478 s) |
| Ordinary shards 0–2 | `ok` (321 s, 306 s, 276 s) |
| `verify` | ordinary: 2,222 unique tests completed, 456 skipped (reported explicitly); snapshot: 987 completed, 108 skipped |

## Not covered

- Multi-shard Flex databases: every Flex fixture had one shard. The cap is per shard.
- The measured budget onset (98–108 attributes) is from one 256 MiB shard; see the spec's open questions.
- Redis Cloud Flex.
